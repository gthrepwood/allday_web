package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	defaultBaseURL   = ""
	sessionCookie    = "allday_session"
	defaultSecondary = ""
	defaultDatastore = "todo"
)

var (
	baseURL          string
	secondaryBaseURL string
	activeBackend    string
	datastore        string
	templates        *template.Template
	sessions         = make(map[string]*session)
	mu               sync.Mutex
	version          string
	showBarrier      bool
	logResponse      bool
	logRequest       string // "on", "off", "detailed"
	logWsEvents      bool
)

func init() {
	showBarrier = os.Getenv("SHOW_BARRIER") == "true"
	logResponse = os.Getenv("LOG_RESPONSE") == "true"
	logRequest = os.Getenv("LOG_REQUEST")
	if logRequest == "" {
		logRequest = "off"
	}
	logWsEvents = os.Getenv("LOG_WS_EVENTS") == "true"
	secondaryBaseURL = os.Getenv("SECONDARY_BASE_URL")
	if secondaryBaseURL == "" {
		secondaryBaseURL = defaultSecondary
	}
	datastore = os.Getenv("DATASTORE")
	if datastore == "" {
		datastore = defaultDatastore
	}
}

func logBarrier() {
	if !showBarrier {
		return
	}
	log.Println("==============================")
}

type session struct {
	Username string
	Token    string
}

type pageData struct {
	Error     string
	Message   string
	ID        string
	Key       string
	Text      string
	Fields    map[string]string
	Backend   string
	Secondary string
	Active    string
	Username  string
	Datastore string
}

type record struct {
	ID      string `json:"id"`
	Key     string `json:"key"`
	Value   string `json:"value"`
	AddedAt string `json:"added_at"`
	Owner   string `json:"owner"`
}

type datastoreResp struct {
	Datastore string      `json:"datastore"`
	Rules     interface{} `json:"rules"`
	Records   []record    `json:"records"`
}

type todoItem struct {
	ID    string
	Key   string
	Text  string
	Done  bool
	Owner string
}

type listData struct {
	Items []todoItem
	pageData
}

func main() {
	var err error
	baseURL = os.Getenv("API_BASE_URL")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	activeBackend = baseURL
	version = readVersion()
	templates, err = template.ParseGlob("templates/*.html")
	if err != nil {
		log.Fatalf("parse templates: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", rootHandler)
	mux.HandleFunc("/admin", adminHandler)
	mux.HandleFunc("/admin/call", adminProxyHandler)
	mux.HandleFunc("/newuser", newUserHandler)
	mux.HandleFunc("/getdefaults", getDefaultsHandler)
	mux.HandleFunc("/getdatastore", requireAuth(getDatastoreHandler))
	mux.HandleFunc("/keysindatastore", requireAuth(keysInDatastoreHandler))
	mux.HandleFunc("/refresh", refreshHandler)
	mux.HandleFunc("/settings", requireAuth(settingsHandler))
	mux.HandleFunc("/ws", wsProxyHandler)
	mux.HandleFunc("/list", listHandler)
	mux.HandleFunc("/login", loginHandler)
	mux.HandleFunc("/add", addHandler)
	mux.HandleFunc("/update", updateHandler)
	mux.HandleFunc("/delete", deleteHandler)
	mux.HandleFunc("/removeCompleted", requireAuth(removeCompletedHandler))
	mux.HandleFunc("/rename", renameHandler)
	mux.HandleFunc("/toggle", toggleHandler)
	mux.HandleFunc("/logout", logoutHandler)

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8082"
	}
	log.Printf("allday_web v%s listening on %s (backend %s)", version, addr, baseURL)
	if err := http.ListenAndServe(addr, loggingMiddleware(mux)); err != nil {
		log.Fatal(err)
	}
}

func rootHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	var username string
	username = s.Username
	render(w, "root.html", pageData{
		Backend:  baseURL,
		Username: username,
	})
}

func adminHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	render(w, "admin.html", pageData{
		Backend:   baseURL,
		Secondary: secondaryBaseURL,
		Active:    activeBackend,
		Username:  s.Username,
	})
}

type adminProxyReq struct {
	Path   string          `json:"path"`
	Method string          `json:"method"`
	Body   json.RawMessage `json:"body"`
}

func adminProxyHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Admin-Token")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req adminProxyReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if req.Path == "" {
		http.Error(w, "path is required", http.StatusBadRequest)
		return
	}
	if req.Method == "" {
		req.Method = http.MethodPost
	}

	token := r.Header.Get("X-Admin-Token")

	// Fall back to the session bearer token when no admin token is provided.
	if token == "" {
		if s := currentSession(r); s != nil {
			token = s.Token
		}
	}

	var body io.Reader
	if len(req.Body) > 0 {
		body = bytes.NewReader(req.Body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, baseURL+req.Path, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(respBody)
}

func newUserHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if req.Token == "" || strings.TrimSpace(req.Username) == "" || req.Password == "" {
		http.Error(w, "token, username, and password are required", http.StatusBadRequest)
		return
	}
	payload, err := json.Marshal(map[string]string{
		"token":    req.Token,
		"username": req.Username,
		"password": req.Password,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := proxyToBackend(w, "/newuser", http.MethodPost, bytes.NewReader(payload), false, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func proxyToBackend(w http.ResponseWriter, path, method string, body io.Reader, setAuth bool, r *http.Request) error {
	var token string
	if setAuth {
		s := currentSession(r)
		if s != nil {
			token = s.Token
		}
	}
	var bodyStr string
	var bodyReader io.Reader = body
	if body != nil {
		bodyBytes, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		bodyStr = string(bodyBytes)
		bodyReader = bytes.NewReader(bodyBytes)
		logBackendRequest(method, path, token, bodyStr)
	} else {
		logBackendRequest(method, path, token, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var u *url.URL
	u, err := url.Parse(baseURL + path)
	if err != nil {
		return err
	}
	if body != nil {
		q := u.Query()
		// body is JSON already; no query manipulation needed
		_ = q
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return err
	}
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(respBody)
	return nil
}

func getDefaultsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	topic := r.URL.Query().Get("topic")
	if topic == "" {
		topic = "todo"
	}
	path := "/getdefaults?topic=" + url.QueryEscape(topic)
	if err := proxyToBackend(w, path, http.MethodGet, nil, false, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func getDatastoreHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	datastoreName := r.URL.Query().Get("datastore")
	if datastoreName == "" {
		datastoreName = datastore
	}
	path := "/getdatastore?datastore=" + url.QueryEscape(datastoreName)
	if err := proxyToBackend(w, path, http.MethodGet, nil, true, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func keysInDatastoreHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	datastoreName := r.URL.Query().Get("datastore")
	if datastoreName == "" {
		datastoreName = datastore
	}
	path := "/keysindatastore?datastore=" + url.QueryEscape(datastoreName)
	if err := proxyToBackend(w, path, http.MethodGet, nil, true, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func refreshHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := proxyToBackend(w, "/refresh", http.MethodGet, nil, true, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func wsProxyHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("ws proxy: client upgrade failed: %v", err)
		return
	}
	defer clientConn.Close()

	backendURL := baseURL + "/getdatastorews?datastore=" + datastore
	u, err := url.Parse(backendURL)
	if err != nil {
		log.Printf("ws proxy: parse backend URL failed: %v", err)
		return
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	}

	header := make(http.Header)
	header.Set("Authorization", "Bearer "+s.Token)

	dialer := websocket.Dialer{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	backendConn, _, err := dialer.Dial(u.String(), header)
	if err != nil {
		log.Printf("ws proxy: backend dial failed: %v", err)
		return
	}
	defer backendConn.Close()

	errc := make(chan error, 2)
	go func() { errc <- copyWS(clientConn, backendConn, "client->backend") }()
	go func() { errc <- copyWS(backendConn, clientConn, "backend->client") }()
	<-errc
}

func copyWS(dst, src *websocket.Conn, direction string) error {
	for {
		_, msg, err := src.ReadMessage()
		if err != nil {
			log.Printf("ws proxy: %s connection closed: %v", direction, err)
			return err
		}
		if logWsEvents {
			log.Printf("ws proxy: %s msg=%s", direction, string(msg))
		}
		if err := dst.WriteMessage(websocket.TextMessage, msg); err != nil {
			log.Printf("ws proxy: %s write failed: %v", direction, err)
			return err
		}
	}
}

func settingsHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	var body io.Reader
	if r.Method == http.MethodPost {
		body = r.Body
	}
	if err := proxyToBackend(w, "/settings", r.Method, body, true, r); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

func currentSession(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	return sessions[c.Value]
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentSession(r) == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}

func loginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		render(w, "login.html", pageData{})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")
	if username == "" || password == "" {
		render(w, "login.html", pageData{Error: "username and password are required"})
		return
	}

	type loginResp struct {
		AccesToken string `json:"AccesToken"`
		Version    string `json:"Version"`
	}
	body, err := doRequest(http.MethodPost, "/login", "", map[string]string{
		"loginname": username,
		"password":  password,
	})
	if err != nil {
		render(w, "login.html", pageData{Error: fmt.Sprintf("login request failed: %v", err)})
		return
	}
	var lr loginResp
	if err := json.Unmarshal(body, &lr); err != nil || lr.AccesToken == "" {
		render(w, "login.html", pageData{Error: "invalid login response"})
		return
	}

	s := &session{Username: username, Token: lr.AccesToken}
	id := newSessionID()
	mu.Lock()
	sessions[id] = s
	mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true})
	log.Printf("user %s logged in (version %s)", username, lr.Version)
	http.Redirect(w, r, "/list", http.StatusFound)
}

func listHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	pd := pageData{
		Message:   r.URL.Query().Get("message"),
		Error:     r.URL.Query().Get("error"),
		Datastore: datastore,
		Username:  s.Username,
	}

	body, err := doRequest(http.MethodGet, "/getdatastore?datastore="+datastore, s.Token, nil)
	if err != nil {
		render(w, "list.html", listData{Items: nil, pageData: pd})
		return
	}
	var dr datastoreResp
	if err := json.Unmarshal(body, &dr); err != nil {
		render(w, "list.html", listData{Items: nil, pageData: pd})
		return
	}

	items := make([]todoItem, 0, len(dr.Records))
	for _, rec := range dr.Records {
		items = append(items, recordToItem(rec))
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Text < items[j].Text
	})

	render(w, "list.html", listData{Items: items, pageData: pd})
}

func recordToItem(rec record) todoItem {
	item := todoItem{ID: rec.ID, Key: rec.Key, Owner: rec.Owner}
	var tv struct {
		Text interface{} `json:"text"`
		Done interface{} `json:"done"`
	}
	if err := json.Unmarshal([]byte(rec.Value), &tv); err == nil {
		var gotText bool
		switch v := tv.Text.(type) {
		case string:
			item.Text = v
			gotText = true
		case float64:
			item.Text = fmt.Sprintf("%v", v)
			gotText = true
		case json.Number:
			item.Text = v.String()
			gotText = true
		default:
			if tv.Text != nil {
				item.Text = fmt.Sprintf("%v", tv.Text)
				gotText = true
			}
		}
		if !gotText {
			item.Text = rec.Value
		}
		switch v := tv.Done.(type) {
		case bool:
			item.Done = v
		case string:
			item.Done = strings.EqualFold(v, "true") || v == "1"
		case float64:
			item.Done = v != 0
		default:
			item.Done = false
		}
	} else {
		item.Text = rec.Value
	}
	return item
}

func valueToMap(val string) map[string]string {
	fields := make(map[string]string)
	if val == "" {
		return fields
	}
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(val), &raw); err != nil {
		fields["text"] = val
		return fields
	}
	for k, v := range raw {
		fields[k] = fmt.Sprintf("%v", v)
	}
	return fields
}

func buildTodoValue(origValue string, fields map[string]string) (string, error) {
	orig := map[string]interface{}{}
	if origValue != "" {
		if err := json.Unmarshal([]byte(origValue), &orig); err != nil {
			orig = map[string]interface{}{}
		}
	}
	done := false
	if v, ok := fields["done"]; ok {
		if b, err := strconvBool(v); err == nil {
			done = b
		}
	}
	orig["done"] = done
	for _, k := range []string{"text", "notes", "emoji"} {
		if v, ok := fields[k]; ok {
			orig[k] = v
		}
	}
	if v, ok := fields["color"]; ok {
		if n, err := strconvAtoi(v); err == nil {
			orig["color"] = n
		} else {
			orig["color"] = v
		}
	}
	jb, err := json.Marshal(orig)
	if err != nil {
		return "", err
	}
	return string(jb), nil
}

func strconvBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("not a bool")
	}
}

func strconvAtoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

func addHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method == http.MethodGet {
		render(w, "add.html", pageData{})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		render(w, "add.html", pageData{Error: "todo text is required"})
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	if key == "" {
		key = "list"
	}
	newValue, err := buildTodoValue("", map[string]string{"text": text, "done": "false"})
	if err != nil {
		render(w, "add.html", pageData{Error: fmt.Sprintf("build value failed: %v", err)})
		return
	}
	body, err := doRequest(http.MethodPost, "/addkey", s.Token, map[string]string{
		"datastore": datastore,
		"key":       key,
		"value":     newValue,
	})
	if err != nil {
		render(w, "add.html", pageData{Error: fmt.Sprintf("add failed: %v", err)})
		return
	}
	log.Printf("add result: %s", body)
	http.Redirect(w, r, "/list?message=added", http.StatusFound)
}

func updateHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	id := r.URL.Query().Get("id")
	if r.Method == http.MethodGet {
		if id == "" {
			http.Redirect(w, r, "/list", http.StatusFound)
			return
		}
		// Load current value to pre-fill the edit form with all fields.
		body, err := doRequest(http.MethodGet, "/getdatastore?datastore="+datastore, s.Token, nil)
		if err != nil {
			render(w, "update.html", pageData{Error: fmt.Sprintf("load failed: %v", err), ID: id})
			return
		}
		var dr datastoreResp
		if err := json.Unmarshal(body, &dr); err != nil {
			render(w, "update.html", pageData{Error: fmt.Sprintf("invalid load: %v", err), ID: id})
			return
		}
		item := todoItem{ID: id}
		for _, rec := range dr.Records {
			if rec.ID == id {
				item = recordToItem(rec)
				break
			}
		}
		render(w, "update.html", pageData{
			ID:     item.ID,
			Key:    item.Key,
			Text:   item.Text,
			Fields: valueToMap(recValue(&dr, id)),
		})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	oldID := r.FormValue("old_id")
	if oldID == "" {
		render(w, "update.html", pageData{Error: "id is required"})
		return
	}
	// Collect all form fields except old_id.
	fields := make(map[string]string)
	for k, vs := range r.PostForm {
		if k == "old_id" {
			continue
		}
		if len(vs) > 0 {
			fields[k] = vs[0]
		}
	}
	// Find the record's key, then delete by id and re-add with same key.
	body, err := doRequest(http.MethodGet, "/getdatastore?datastore="+datastore, s.Token, nil)
	if err != nil {
		render(w, "update.html", pageData{Error: fmt.Sprintf("load failed: %v", err), ID: oldID})
		return
	}
	var dr datastoreResp
	if err := json.Unmarshal(body, &dr); err != nil {
		render(w, "update.html", pageData{Error: fmt.Sprintf("invalid load: %v", err), ID: oldID})
		return
	}
	key := ""
	origValue := ""
	for _, rec := range dr.Records {
		if rec.ID == oldID {
			key = rec.Key
			origValue = rec.Value
			break
		}
	}
	if key == "" {
		render(w, "update.html", pageData{Error: "todo not found", ID: oldID})
		return
	}
	if _, err := doRequest(http.MethodDelete, "/delete", s.Token, map[string]string{
		"datastore": datastore,
		"id":        oldID,
	}); err != nil {
		render(w, "update.html", pageData{Error: fmt.Sprintf("delete old failed: %v", err), ID: oldID})
		return
	}
	newValue, err := buildTodoValue(origValue, fields)
	if err != nil {
		render(w, "update.html", pageData{Error: fmt.Sprintf("build value failed: %v", err), ID: oldID})
		return
	}
	if _, err := doRequest(http.MethodPost, "/addkey", s.Token, map[string]string{
		"datastore": datastore,
		"key":       key,
		"value":     newValue,
	}); err != nil {
		render(w, "update.html", pageData{Error: fmt.Sprintf("add new failed: %v", err), ID: oldID})
		return
	}
	http.Redirect(w, r, "/list?message=updated", http.StatusFound)
}

func recValue(dr *datastoreResp, id string) string {
	for _, rec := range dr.Records {
		if rec.ID == id {
			return rec.Value
		}
	}
	return ""
}

func deleteHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	id := r.URL.Query().Get("id")
	if r.Method == http.MethodGet {
		render(w, "delete.html", pageData{ID: id})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if id == "" {
		id = r.FormValue("id")
	}
	if id == "" {
		render(w, "delete.html", pageData{Error: "id is required"})
		return
	}
	body, err := doRequest(http.MethodDelete, "/delete", s.Token, map[string]string{
		"datastore": datastore,
		"id":        id,
	})
	if err != nil {
		render(w, "delete.html", pageData{Error: fmt.Sprintf("delete failed: %v", err)})
		return
	}
	log.Printf("delete result: %s", body)
	http.Redirect(w, r, "/list?message=deleted", http.StatusFound)
}

func removeCompletedHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := doRequest(http.MethodGet, "/getdatastore?datastore="+datastore, s.Token, nil)
	if err != nil {
		render(w, "list.html", listData{Items: nil, pageData: pageData{Error: fmt.Sprintf("load failed: %v", err)}})
		return
	}
	var dr datastoreResp
	if err := json.Unmarshal(body, &dr); err != nil {
		render(w, "list.html", listData{Items: nil, pageData: pageData{Error: fmt.Sprintf("invalid load: %v", err)}})
		return
	}

	for _, rec := range dr.Records {
		var tv struct {
			Done interface{} `json:"done"`
		}
		if err := json.Unmarshal([]byte(rec.Value), &tv); err != nil || tv.Done == nil {
			continue
		}
		var done bool
		switch v := tv.Done.(type) {
		case bool:
			done = v
		case string:
			done = strings.EqualFold(v, "true") || v == "1"
		case float64:
			done = v != 0
		}
		if done {
			doRequest(http.MethodDelete, "/delete", s.Token, map[string]string{
				"datastore": datastore,
				"id":        rec.ID,
			})
		}
	}

	http.Redirect(w, r, "/list?message=removed completed", http.StatusFound)
}

func renameHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method == http.MethodGet {
		render(w, "rename.html", pageData{})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	oldKey := strings.TrimSpace(r.FormValue("old_key"))
	newKey := strings.TrimSpace(r.FormValue("new_key"))
	if oldKey == "" || newKey == "" {
		render(w, "rename.html", pageData{Error: "old key and new key are required"})
		return
	}
	body, err := doRequest(http.MethodPost, "/rename", s.Token, map[string]string{
		"datastore": datastore,
		"old_key":   oldKey,
		"new_key":   newKey,
	})
	if err != nil {
		render(w, "rename.html", pageData{Error: fmt.Sprintf("rename failed: %v", err)})
		return
	}
	log.Printf("rename result: %s", body)
	http.Redirect(w, r, "/list?message=renamed", http.StatusFound)
}

func toggleHandler(w http.ResponseWriter, r *http.Request) {
	s := currentSession(r)
	if s == nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.FormValue("id")
	done := r.FormValue("done") == "true"
	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	// Find the record by id, then update its key's value with done flipped.
	body, err := doRequest(http.MethodGet, "/getdatastore?datastore="+datastore, s.Token, nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("load failed: %v", err), http.StatusInternalServerError)
		return
	}
	var dr datastoreResp
	if err := json.Unmarshal(body, &dr); err != nil {
		http.Error(w, fmt.Sprintf("invalid load: %v", err), http.StatusInternalServerError)
		return
	}
	item := todoItem{ID: id}
	origValue := ""
	found := false
	for _, rec := range dr.Records {
		if rec.ID == id {
			item = recordToItem(rec)
			origValue = rec.Value
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "todo not found", http.StatusNotFound)
		return
	}
	item.Done = done
	// Update the existing record in place by id, so toggling does not create a new todo.
	// /addkey with an id updates that record; without an id it would create a new one.
	// /update by key would update ALL records sharing that key, so we use /addkey+id.
	fields := map[string]string{
		"text": item.Text,
		"done": fmt.Sprintf("%v", item.Done),
	}
	newValue, err := buildTodoValue(origValue, fields)
	if err != nil {
		http.Error(w, fmt.Sprintf("toggle failed: %v", err), http.StatusInternalServerError)
		return
	}
	if _, err := doRequest(http.MethodPost, "/addkey", s.Token, map[string]string{
		"datastore": datastore,
		"key":       item.Key,
		"value":     newValue,
		"id":        item.ID,
	}); err != nil {
		http.Error(w, fmt.Sprintf("toggle failed: %v", err), http.StatusInternalServerError)
		return
	}
	log.Printf("toggle result: %s", body)
	http.Redirect(w, r, "/list?message=toggled", http.StatusFound)
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err == nil && c.Value != "" {
		mu.Lock()
		delete(sessions, c.Value)
		mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusFound)
}

func render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func doRequest(method, path, token string, body any) ([]byte, error) {
	var r io.Reader
	var bodyStr string
	if body != nil {
		jb, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(jb)
		bodyStr = string(jb)
		logBackendRequest(method, path, token, bodyStr)
	} else {
		logBackendRequest(method, path, token, "")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var respBody []byte
	var respErr error
	usedSecondary := false
	// Try primary backend first.
	respBody, respErr = doRequestOnce(ctx, method, baseURL+path, token, body, r)
	if respErr != nil && (errors.Is(respErr, context.DeadlineExceeded) || errors.Is(respErr, context.Canceled)) {
		log.Printf("primary backend %s %s timed out, falling back to %s", method, path, secondaryBaseURL)
		logBarrier()
		usedSecondary = true
		ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel2()
		respBody, respErr = doRequestOnce(ctx2, method, secondaryBaseURL+path, token, body, r)
	}
	if respErr != nil {
		return nil, respErr
	}
	if usedSecondary {
		mu.Lock()
		activeBackend = secondaryBaseURL
		mu.Unlock()
	} else {
		mu.Lock()
		activeBackend = baseURL
		mu.Unlock()
	}
	if logResponse {
		log.Printf("<- backend %s %s status=ok body=%s", method, path, respBody)
	}
	logBarrier()
	return respBody, nil
}

func doRequestOnce(ctx context.Context, method, url, token string, body any, r io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("backend error %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return respBody, nil
}

func logBackendRequest(method, path, token, body string) {
	if logRequest == "off" {
		return
	}
	parts := []string{"curl", "-X", method, "'" + baseURL + path + "'"}
	if body != "" {
		parts = append(parts, "-H", "'Content-Type: application/json'")
	}
	if token != "" {
		parts = append(parts, "-H", "'Authorization: Bearer <token>'")
	}
	if body != "" && logRequest == "detailed" {
		parts = append(parts, "-d", "'"+body+"'")
	}
	log.Printf("%s", strings.Join(parts, " "))
	logBarrier()
}

func newSessionID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return base64.URLEncoding.EncodeToString(b)
}

func newTodoKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return base64.URLEncoding.EncodeToString(b)
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if logRequest != "off" {
			log.Printf("-> %s %s from %s", r.Method, r.URL.Path, r.RemoteAddr)
			logBarrier()
		}
		next.ServeHTTP(w, r)
	})
}

func readVersion() string {
	data, err := os.ReadFile("VERSION")
	if err != nil {
		return "0.0.0"
	}
	return strings.TrimSpace(string(data))
}
