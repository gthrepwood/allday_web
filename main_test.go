package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNewSessionID(t *testing.T) {
	id1 := newSessionID()
	id2 := newSessionID()
	if id1 == "" {
		t.Fatal("newSessionID returned empty string")
	}
	if id1 == id2 {
		t.Fatal("newSessionID returned duplicate IDs")
	}
	if _, err := base64.URLEncoding.DecodeString(id1); err != nil {
		t.Fatalf("newSessionID not valid base64: %v", err)
	}
}

func TestCurrentSession(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if s := currentSession(req); s != nil {
		t.Fatal("expected nil session with no cookie")
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: ""})
	if s := currentSession(req); s != nil {
		t.Fatal("expected nil session with empty cookie value")
	}

	mu.Lock()
	sessions["abc"] = &session{Username: "alice", Token: "tok"}
	mu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "abc"})
	s := currentSession(req)
	if s == nil || s.Username != "alice" || s.Token != "tok" {
		t.Fatalf("expected session for alice, got %+v", s)
	}
}

func TestLoggingMiddleware(t *testing.T) {
	called := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	mw := loggingMiddleware(handler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	mw.ServeHTTP(w, req)
	if !called {
		t.Fatal("inner handler not called")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestRequireAuth(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mw := requireAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/add", nil)
	w := httptest.NewRecorder()
	mw.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/login" {
		t.Fatalf("expected redirect to /login, got %s", loc)
	}

	mu.Lock()
	sessions["xyz"] = &session{Username: "bob", Token: "tok2"}
	mu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/add", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "xyz"})
	w = httptest.NewRecorder()
	mw.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with session, got %d", w.Code)
	}
}

func TestRootHandler(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	// no session -> redirects to /login
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	rootHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/login" {
		t.Fatalf("expected redirect to /login, got %q", loc)
	}

	// with session -> renders root page (logged in)
	mu.Lock()
	sessions["uu"] = &session{Username: "bob", Token: "tok3"}
	mu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "uu"})
	w = httptest.NewRecorder()
	rootHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "bob") {
		t.Fatal("expected username bob on root page")
	}
}

func TestRootHandlerNotFound(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	w := httptest.NewRecorder()
	rootHandler(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestLogoutHandler(t *testing.T) {
	mu.Lock()
	sessions["bye"] = &session{Username: "carl", Token: "tok4"}
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "bye"})
	w := httptest.NewRecorder()
	logoutHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/login" {
		t.Fatalf("expected /login, got %s", w.Header().Get("Location"))
	}

	cookies := w.Result().Cookies()
	found := false
	for _, c := range cookies {
		if c.Name == sessionCookie && c.MaxAge == -1 {
			found = true
		}
	}
	if !found {
		t.Fatal("expected session cookie to be cleared (MaxAge=-1)")
	}

	mu.Lock()
	if _, ok := sessions["bye"]; ok {
		t.Fatal("session not removed from map on logout")
	}
	mu.Unlock()
}

func TestLogRequest(t *testing.T) {
	logBackendRequest(http.MethodGet, "/login", "", "")
	logBackendRequest(http.MethodPost, "/addkey", "tok", `{"datastore":"todo","key":"x","value":"y"}`)
}

func TestDoRequestError(t *testing.T) {
	origBaseURL := baseURL
	baseURL = "http://127.0.0.1:1"
	defer func() { baseURL = origBaseURL }()

	_, err := doRequest(http.MethodGet, "/getdatastore?datastore=todo", "tok", nil)
	if err == nil {
		t.Fatal("expected error for unreachable backend")
	}
}

func TestDoRequestSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	body, err := doRequest(http.MethodGet, "/getdatastore?datastore=todo", "tok", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("unexpected body: %s", body)
	}
}

func TestDoRequestNonJSONBody(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"count":1}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	body, err := doRequest(http.MethodPost, "/addkey", "tok", map[string]string{"datastore": "todo", "key": "k", "value": "v"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(body), `"count":1`) {
		t.Fatalf("unexpected body: %s", body)
	}
}

func TestDoRequestBackendError(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"invalid token"}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	_, err := doRequest(http.MethodGet, "/getdatastore?datastore=todo", "badtok", nil)
	if err == nil {
		t.Fatal("expected error for 401 response")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 in error, got: %v", err)
	}
}

func parseTemplatesForTest() error {
	var err error
	templates, err = template.ParseGlob("templates/*.html")
	return err
}

func TestLoginHandlerGET(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	w := httptest.NewRecorder()
	loginHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "Login") {
		t.Fatal("expected login form")
	}
}

func TestLoginHandlerMissingCreds(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("username", "")
	form.Set("password", "")
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	loginHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "required") {
		t.Fatal("expected error about required fields")
	}
}

func TestLoginHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"AccesToken":"abc123","Version":"1.0"}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("username", "alice")
	form.Set("password", "secret")
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	loginHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list" {
		t.Fatalf("expected redirect to /list, got %s", w.Header().Get("Location"))
	}

	mu.Lock()
	var found bool
	for id, s := range sessions {
		if s.Username == "alice" && s.Token == "abc123" && id != "" {
			found = true
		}
	}
	mu.Unlock()
	if !found {
		t.Fatal("session not created after login")
	}

	cookies := w.Result().Cookies()
	foundCookie := false
	for _, c := range cookies {
		if c.Name == sessionCookie && c.Value != "" {
			foundCookie = true
		}
	}
	if !foundCookie {
		t.Fatal("session cookie not set")
	}
}

func TestListHandlerNoSession(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/list", nil)
	w := httptest.NewRecorder()
	listHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/login" {
		t.Fatalf("expected /login, got %s", w.Header().Get("Location"))
	}
}

func TestListHandlerWrongMethod(t *testing.T) {
	mu.Lock()
	sessions["x"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/list", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "x"})
	w := httptest.NewRecorder()
	listHandler(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestListHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/getdatastore" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"datastore":"todo","records":[{"id":"1","key":"buy milk","value":"{\"text\":\"buy milk\",\"done\":false}","added_at":"2026-01-01T00:00:00Z"}]}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["l"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/list", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "l"})
	w := httptest.NewRecorder()
	listHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "buy milk") {
		t.Fatal("expected todo item in list")
	}
}

func TestAddHandlerGETNoSession(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/add", nil)
	w := httptest.NewRecorder()
	addHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
}

func TestAddHandlerGET(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/add", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	addHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestAddHandlerMissingText(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("text", "")
	req := httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	addHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "required") {
		t.Fatal("expected error about required text")
	}
}

func TestAddHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/addkey" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"count":1}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("text", "buy eggs")
	req := httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	addHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list?message=added" {
		t.Fatalf("expected /list?message=added, got %s", w.Header().Get("Location"))
	}
}

func TestUpdateHandlerGETNoID(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/update", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list" {
		t.Fatalf("expected /list, got %s", w.Header().Get("Location"))
	}
}

func TestUpdateHandlerGET(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/update?id=old-id", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestUpdateHandlerMissingID(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("old_id", "")
	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "required") {
		t.Fatal("expected error about required id")
	}
}

func TestUpdateHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	var deleteCalled, addCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"old-id","key":"old text","value":"{\"text\":\"old text\",\"done\":false}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/delete":
			deleteCalled = true
			io.WriteString(w, `{"deleted":1}`)
		case "/addkey":
			addCalled = true
			io.WriteString(w, `{"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("old_id", "old-id")
	form.Set("key", "old text")
	form.Set("text", "new text")
	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if !deleteCalled || !addCalled {
		t.Fatalf("expected delete and addkey called, delete=%v add=%v", deleteCalled, addCalled)
	}
}

func TestDeleteHandlerGET(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/delete?id=rm-id", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	deleteHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestDeleteHandlerMissingID(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/delete", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	deleteHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "required") {
		t.Fatal("expected error about required id")
	}
}

func TestDeleteHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/delete" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"deleted":1}`)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	form := url.Values{}
	form.Set("id", "rm-id")
	req := httptest.NewRequest(http.MethodPost, "/delete", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	deleteHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list?message=deleted" {
		t.Fatalf("expected /list?message=deleted, got %s", w.Header().Get("Location"))
	}
}

func TestToggleHandlerNoSession(t *testing.T) {
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	form := url.Values{}
	form.Set("id", "k")
	form.Set("done", "true")
	req := httptest.NewRequest(http.MethodPost, "/toggle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	toggleHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
}

func TestToggleHandlerWrongMethod(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/toggle", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	toggleHandler(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestToggleHandlerMissingID(t *testing.T) {
	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	form := url.Values{}
	form.Set("done", "true")
	req := httptest.NewRequest(http.MethodPost, "/toggle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	toggleHandler(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestToggleHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/getdatastore" {
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"k","key":"k","value":"{\"text\":\"k\",\"done\":false}","added_at":"2026-01-01T00:00:00Z"}]}`)
			return
		}
		if r.URL.Path == "/delete" {
			io.WriteString(w, `{"deleted":1}`)
			return
		}
		if r.URL.Path == "/addkey" {
			io.WriteString(w, `{"count":1}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	form := url.Values{}
	form.Set("id", "k")
	form.Set("done", "true")
	req := httptest.NewRequest(http.MethodPost, "/toggle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	toggleHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list?message=toggled" {
		t.Fatalf("expected /list?message=toggled, got %s", w.Header().Get("Location"))
	}
}

func TestTogglePreservesNotesEmojiColor(t *testing.T) {
	origBaseURL := baseURL
	var addBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"k","key":"k","value":"{\"text\":\"k\",\"done\":false,\"notes\":\"buy milk\",\"emoji\":\"\u26a1\",\"color\":5}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/delete":
			io.WriteString(w, `{"deleted":1}`)
		case "/addkey":
			b, _ := io.ReadAll(r.Body)
			addBody = string(b)
			io.WriteString(w, `{"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	form := url.Values{}
	form.Set("id", "k")
	form.Set("done", "true")
	req := httptest.NewRequest(http.MethodPost, "/toggle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	toggleHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	var outer map[string]interface{}
	if err := json.Unmarshal([]byte(addBody), &outer); err != nil {
		t.Fatalf("addkey body not JSON: %s err=%v", addBody, err)
	}
	var val map[string]interface{}
	if err := json.Unmarshal([]byte(outer["value"].(string)), &val); err != nil {
		t.Fatalf("addkey value not JSON: %s err=%v", outer["value"], err)
	}
	if val["done"] != true {
		t.Fatalf("expected done true, got %v", val["done"])
	}
	if val["text"] != "k" {
		t.Fatalf("expected text 'k', got %v", val["text"])
	}
	if val["notes"] != "buy milk" {
		t.Fatalf("expected notes 'buy milk', got %v", val["notes"])
	}
	if val["emoji"] != "\u26a1" {
		t.Fatalf("expected emoji, got %v", val["emoji"])
	}
	if val["color"] != float64(5) {
		t.Fatalf("expected color number 5, got %v (%T)", val["color"], val["color"])
	}
}

func TestToggleUpdatesInPlaceIncludesId(t *testing.T) {
	origBaseURL := baseURL
	var addBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"keep-id","key":"k","value":"{\"text\":\"k\",\"done\":false}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/addkey":
			b, _ := io.ReadAll(r.Body)
			addBody = string(b)
			io.WriteString(w, `{"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	form := url.Values{}
	form.Set("id", "keep-id")
	form.Set("done", "true")
	req := httptest.NewRequest(http.MethodPost, "/toggle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	toggleHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	var outer map[string]interface{}
	if err := json.Unmarshal([]byte(addBody), &outer); err != nil {
		t.Fatalf("addkey body not JSON: %s err=%v", addBody, err)
	}
	if id, ok := outer["id"].(string); !ok || id != "keep-id" {
		t.Fatalf("expected addkey to include id 'keep-id' to update in place, got id=%v (present=%v)", outer["id"], ok)
	}
	// Ensure the value JSON still has the toggled done=true and preserved text.
	var val map[string]interface{}
	if err := json.Unmarshal([]byte(outer["value"].(string)), &val); err != nil {
		t.Fatalf("addkey value not JSON: %s err=%v", outer["value"], err)
	}
	if val["done"] != true {
		t.Fatalf("expected done true after toggle, got %v", val["done"])
	}
	if val["text"] != "k" {
		t.Fatalf("expected text 'k' preserved, got %v", val["text"])
	}
}

func TestUpdatePreservesTypes(t *testing.T) {
	origBaseURL := baseURL
	var addBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"old-id","key":"k","value":"{\"text\":\"old\",\"done\":true,\"notes\":\"x\",\"emoji\":\"y\",\"color\":1}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/delete":
			io.WriteString(w, `{"deleted":1}`)
		case "/addkey":
			b, _ := io.ReadAll(r.Body)
			addBody = string(b)
			io.WriteString(w, `{"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("old_id", "old-id")
	form.Set("text", "42")
	form.Set("notes", "100")
	form.Set("emoji", "z")
	form.Set("color", "16644283")
	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	var outer map[string]interface{}
	if err := json.Unmarshal([]byte(addBody), &outer); err != nil {
		t.Fatalf("addkey body not JSON: %s err=%v", addBody, err)
	}
	var val map[string]interface{}
	if err := json.Unmarshal([]byte(outer["value"].(string)), &val); err != nil {
		t.Fatalf("addkey value not JSON: %s err=%v", outer["value"], err)
	}
	if val["text"] != "42" {
		t.Fatalf("expected text string '42', got %v (%T)", val["text"], val["text"])
	}
	if val["notes"] != "100" {
		t.Fatalf("expected notes string '100', got %v (%T)", val["notes"], val["notes"])
	}
	if val["emoji"] != "z" {
		t.Fatalf("expected emoji string 'z', got %v", val["emoji"])
	}
	if val["color"] != float64(16644283) {
		t.Fatalf("expected color number 16644283, got %v (%T)", val["color"], val["color"])
	}
	if val["done"] != false {
		t.Fatalf("expected done false when unchecked, got %v", val["done"])
	}
}

func TestUpdateUncheckDone(t *testing.T) {
	origBaseURL := baseURL
	var addBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[{"id":"old-id","key":"k","value":"{\"text\":\"old\",\"done\":true,\"notes\":\"x\"}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/delete":
			io.WriteString(w, `{"deleted":1}`)
		case "/addkey":
			b, _ := io.ReadAll(r.Body)
			addBody = string(b)
			io.WriteString(w, `{"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["a"] = &session{Username: "a", Token: "t"}
	mu.Unlock()
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	form := url.Values{}
	form.Set("old_id", "old-id")
	form.Set("text", "old")
	form.Set("notes", "x")
	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "a"})
	w := httptest.NewRecorder()
	updateHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	var outer map[string]interface{}
	if err := json.Unmarshal([]byte(addBody), &outer); err != nil {
		t.Fatalf("addkey body not JSON: %s err=%v", addBody, err)
	}
	var val map[string]interface{}
	if err := json.Unmarshal([]byte(outer["value"].(string)), &val); err != nil {
		t.Fatalf("addkey value not JSON: %s err=%v", outer["value"], err)
	}
	if _, ok := val["done"]; !ok {
		t.Fatal("expected done key to be present")
	}
	if val["done"] != false {
		t.Fatalf("expected done false when unchecked, got %v", val["done"])
	}
}

func TestRender(t *testing.T) {
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	w := httptest.NewRecorder()
	render(w, "login.html", pageData{Error: "bad"})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "bad") {
		t.Fatal("expected error in rendered body")
	}
}

func TestRenderMissingTemplate(t *testing.T) {
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	w := httptest.NewRecorder()
	render(w, "does-not-exist.html", pageData{})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for missing template, got %d", w.Code)
	}
}

func TestRecordToItemLenient(t *testing.T) {
	// text as number, fields out of order
	rec := record{ID: "1", Key: "k", Value: `{"done":false,"text":111,"emoji":"🚀"}`}
	item := recordToItem(rec)
	if item.Text != "111" {
		t.Fatalf("expected text '111', got %q", item.Text)
	}
	if item.Done != false {
		t.Fatalf("expected done false, got %v", item.Done)
	}

	// missing done field
	rec = record{ID: "2", Key: "k", Value: `{"text":"hello"}`}
	item = recordToItem(rec)
	if item.Done != false {
		t.Fatalf("expected done false when missing, got %v", item.Done)
	}

	// missing text field falls back to raw value
	rec = record{ID: "3", Key: "k", Value: `{"done":true}`}
	item = recordToItem(rec)
	if item.Text != `{"done":true}` {
		t.Fatalf("expected raw value fallback, got %q", item.Text)
	}

	// done as string "true"
	rec = record{ID: "4", Key: "k", Value: `{"done":"true","text":"x"}`}
	item = recordToItem(rec)
	if item.Done != true {
		t.Fatalf("expected done true from string, got %v", item.Done)
	}

	// invalid JSON value falls back to raw value
	rec = record{ID: "5", Key: "k", Value: `not-json`}
	item = recordToItem(rec)
	if item.Text != "not-json" {
		t.Fatalf("expected raw value fallback, got %q", item.Text)
	}
}

func TestFullFlow(t *testing.T) {
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	// In-memory mock backend state.
	type todoRec struct {
		ID      string `json:"id"`
		Key     string `json:"key"`
		Value   string `json:"value"`
		AddedAt string `json:"added_at"`
	}
	store := make(map[string]todoRec) // key -> record
	nextID := 0
	newID := func() string { nextID++; return fmt.Sprintf("id-%d", nextID) }

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login":
			var creds struct {
				LoginName string `json:"loginname"`
				Password  string `json:"password"`
			}
			if err := json.NewDecoder(r.Body).Decode(&creds); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if creds.LoginName == "" || creds.Password == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `{"AccesToken":"mock-token-123","Version":"1.0"}`)
		case "/getdatastore":
			token := r.Header.Get("Authorization")
			if token != "Bearer mock-token-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			recs := make([]todoRec, 0, len(store))
			for _, rec := range store {
				recs = append(recs, rec)
			}
			io.WriteString(w, `{"datastore":"todo","records":`+mustMarshal(recs)+`}`)
		case "/addkey":
			token := r.Header.Get("Authorization")
			if token != "Bearer mock-token-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Datastore string `json:"datastore"`
				Key       string `json:"key"`
				Value     string `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			store[req.Key] = todoRec{ID: newID(), Key: req.Key, Value: req.Value, AddedAt: "2026-01-01T00:00:00Z"}
			io.WriteString(w, `{"count":1}`)
		case "/delete":
			token := r.Header.Get("Authorization")
			if token != "Bearer mock-token-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Datastore string `json:"datastore"`
				ID        string `json:"id"`
				Key       string `json:"key"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			target := req.ID
			if target == "" {
				target = req.Key
			}
			deleted := 0
			for k, rec := range store {
				if rec.ID == target || rec.Key == target {
					delete(store, k)
					deleted++
				}
			}
			io.WriteString(w, `{"deleted":`+fmt.Sprintf("%d", deleted)+`}`)
		case "/update":
			token := r.Header.Get("Authorization")
			if token != "Bearer mock-token-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Datastore string `json:"datastore"`
				Key       string `json:"key"`
				Value     string `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if rec, ok := store[req.Key]; ok {
				rec.Value = req.Value
				store[req.Key] = rec
				io.WriteString(w, `{"updated":1}`)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	origBaseURL := baseURL
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	// ---- LOGIN ----
	form := url.Values{}
	form.Set("username", "alice")
	form.Set("password", "secret")
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	loginHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("login: expected redirect, got %d", w.Code)
	}
	// extract session cookie
	var sessCookie string
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			sessCookie = c.Value
		}
	}
	if sessCookie == "" {
		t.Fatal("login: no session cookie set")
	}

	cookie := &http.Cookie{Name: sessionCookie, Value: sessCookie}

	// helper to fetch list and count items matching text
	countItems := func(t *testing.T, wantText string) int {
		req := httptest.NewRequest(http.MethodGet, "/list", nil)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		listHandler(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("list: expected 200, got %d", w.Code)
		}
		body := w.Body.String()
		return strings.Count(body, wantText)
	}

	// ---- ADD ----
	form = url.Values{}
	form.Set("text", "buy milk")
	req = httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	addHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("add: expected redirect, got %d", w.Code)
	}
	if got := countItems(t, "buy milk"); got != 1 {
		t.Fatalf("add: expected 1 item 'buy milk', got %d", got)
	}

	// find the record id for the added item (value JSON contains the text)
	var addedID string
	for _, rec := range store {
		if strings.Contains(rec.Value, "buy milk") {
			addedID = rec.ID
		}
	}
	if addedID == "" {
		t.Fatal("add: item not found in mock store")
	}

	// ---- UPDATE ----
	form = url.Values{}
	form.Set("old_id", addedID)
	form.Set("text", "buy bread")
	req = httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	updateHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("update: expected redirect, got %d", w.Code)
	}
	if got := countItems(t, "buy bread"); got != 1 {
		t.Fatalf("update: expected 1 item 'buy bread', got %d", got)
	}
	if got := countItems(t, "buy milk"); got != 0 {
		t.Fatalf("update: expected 0 items 'buy milk', got %d", got)
	}

	// Re-locate the updated record's id (update re-adds with a new id).
	addedID = ""
	for _, rec := range store {
		if strings.Contains(rec.Value, "buy bread") {
			addedID = rec.ID
		}
	}
	if addedID == "" {
		t.Fatal("update: item not found in mock store after update")
	}

	// ---- DELETE ----
	form = url.Values{}
	form.Set("id", addedID)
	req = httptest.NewRequest(http.MethodPost, "/delete", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	deleteHandler(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("delete: expected redirect, got %d", w.Code)
	}
	if got := countItems(t, "buy bread"); got != 0 {
		t.Fatalf("delete: expected 0 items 'buy bread', got %d", got)
	}
}

func TestRemoveCompletedHandlerSuccess(t *testing.T) {
	origBaseURL := baseURL
	var deleteIDs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getdatastore":
			io.WriteString(w, `{"datastore":"todo","records":[`+
				`{"id":"keep1","key":"k","value":"{\"text\":\"keep\",\"done\":false}","added_at":"2026-01-01T00:00:00Z"},`+
				`{"id":"rm1","key":"k","value":"{\"text\":\"rm1\",\"done\":true}","added_at":"2026-01-01T00:00:00Z"},`+
				`{"id":"rm2","key":"k","value":"{\"text\":\"rm2\",\"done\":true}","added_at":"2026-01-01T00:00:00Z"},`+
				`{"id":"strdone","key":"k","value":"{\"text\":\"str\",\"done\":\"true\"}","added_at":"2026-01-01T00:00:00Z"}]}`)
		case "/delete":
			b, _ := io.ReadAll(r.Body)
			var req struct {
				ID string `json:"id"`
			}
			json.Unmarshal(b, &req)
			deleteIDs = append(deleteIDs, req.ID)
			io.WriteString(w, `{"deleted":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	defer func() { baseURL = origBaseURL }()

	mu.Lock()
	sessions["rc"] = &session{Username: "a", Token: "t"}
	mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/removeCompleted", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "rc"})
	w := httptest.NewRecorder()
	removeCompletedHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if w.Header().Get("Location") != "/list?message=removed completed" {
		t.Fatalf("expected /list?message=removed completed, got %s", w.Header().Get("Location"))
	}

	if len(deleteIDs) != 3 {
		t.Fatalf("expected 3 deletes, got %d: %v", len(deleteIDs), deleteIDs)
	}
	for _, id := range deleteIDs {
		switch id {
		case "rm1", "rm2", "strdone":
		default:
			t.Fatalf("expected to delete completed item, got id %q", id)
		}
	}
}

func TestRemoveCompletedHandlerWrongMethod(t *testing.T) {
	sessions["x"] = &session{Username: "a", Token: "t"}

	req := httptest.NewRequest(http.MethodGet, "/removeCompleted", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "x"})
	w := httptest.NewRecorder()
	removeCompletedHandler(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func mustMarshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestWSProxyHandler(t *testing.T) {
	if err := parseTemplatesForTest(); err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()

	// No session -> 401 unauthorized.
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	w := httptest.NewRecorder()
	wsProxyHandler(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", w.Code)
	}
}

func TestMain(m *testing.T) {
	if err := parseTemplatesForTest(); err != nil {
		panic(err)
	}
	mu.Lock()
	sessions = make(map[string]*session)
	mu.Unlock()
	_ = time.Second
	_ = json.Marshal
}
