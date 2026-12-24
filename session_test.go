package session

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
)

func newTestSessionManager() *scs.SessionManager {
	sessionManager := scs.New()
	sessionManager.Lifetime = 24 * time.Hour
	return sessionManager
}

func TestLoadAndSave(t *testing.T) {
	sessionManager := newTestSessionManager()
	e := echo.New()
	mw := LoadAndSave(sessionManager)

	// Call /put to set the message in the session manager.
	req := httptest.NewRequest(http.MethodGet, "/put", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	h := mw(func(c *echo.Context) error {
		sessionManager.Put(c.Request().Context(), "message", "Hello from a session!")
		return c.String(http.StatusOK, "")
	})

	assert.NoError(t, h(c))
	assert.Equal(t, http.StatusOK, rec.Result().StatusCode)
	assert.Len(t, rec.Result().Cookies(), 1)

	sessionCookie := rec.Result().Cookies()[0]
	assert.Equal(t, "session", sessionCookie.Name)

	// Make a request to /get to see if the message is still there.
	req = httptest.NewRequest(http.MethodGet, "/get", nil)
	req.Header.Set("Cookie", sessionCookie.Name+"="+sessionCookie.Value)

	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)

	h = mw(func(c *echo.Context) error {
		msg := sessionManager.GetString(c.Request().Context(), "message")
		return c.String(http.StatusOK, msg)
	})

	assert.NoError(t, h(c))
	assert.Equal(t, http.StatusOK, rec.Result().StatusCode)
	assert.Equal(t, "Hello from a session!", rec.Body.String())
}

func TestLoadAndSaveDestroyed(t *testing.T) {
	sessionManager := newTestSessionManager()
	e := echo.New()
	mw := LoadAndSave(sessionManager)

	req := httptest.NewRequest(http.MethodGet, "/destroy", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	h := mw(func(c *echo.Context) error {
		sessionManager.Put(c.Request().Context(), "message", "Hello from a session!")
		if err := sessionManager.Destroy(c.Request().Context()); err != nil {
			return err
		}
		return c.String(http.StatusOK, "")
	})

	assert.NoError(t, h(c))

	sessionCookie := rec.Result().Cookies()[0]
	assert.Equal(t, "session", sessionCookie.Name)
	assert.Equal(t, -1, sessionCookie.MaxAge)
}

func TestLoadAndSaveSkipper(t *testing.T) {
	sessionManager := newTestSessionManager()
	e := echo.New()
	mw := LoadAndSaveWithConfig(Config{
		SessionManager: sessionManager,
		Skipper: func(c *echo.Context) bool {
			return true
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/skip", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	h := mw(func(c *echo.Context) error {
		return c.String(http.StatusOK, "")
	})

	assert.NoError(t, h(c))
	assert.Empty(t, rec.Result().Cookies())
}

func TestLoadAndSaveWithConfigPanicsWithoutManager(t *testing.T) {
	assert.Panics(t, func() {
		LoadAndSaveWithConfig(Config{})
	})
}

func TestLoadAndSaveCookieAttributes(t *testing.T) {
	tests := []struct {
		name        string
		configure   func(sm *scs.SessionManager)
		rememberMe  bool
		persistent  bool
		partitioned bool
	}{
		{name: "persistent by default", configure: func(*scs.SessionManager) {}, persistent: true},
		{name: "not persistent", configure: func(sm *scs.SessionManager) { sm.Cookie.Persist = false }},
		{
			name:       "remember me",
			configure:  func(sm *scs.SessionManager) { sm.Cookie.Persist = false },
			rememberMe: true,
			persistent: true,
		},
		{
			name: "partitioned",
			configure: func(sm *scs.SessionManager) {
				sm.Cookie.Persist = false
				sm.Cookie.Partitioned = true
			},
			partitioned: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm := newTestSessionManager()
			tt.configure(sm)

			e := echo.New()
			e.Use(LoadAndSave(sm))
			e.GET("/", func(c *echo.Context) error {
				sm.Put(c.Request().Context(), "message", "hi")
				if tt.rememberMe {
					sm.RememberMe(c.Request().Context(), true)
				}
				return c.NoContent(http.StatusNoContent)
			})

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

			cookies := rec.Result().Cookies()
			if !assert.Len(t, cookies, 1) {
				return
			}
			assert.Equal(t, tt.persistent, cookies[0].MaxAge > 0)
			assert.Equal(t, tt.persistent, !cookies[0].Expires.IsZero())
			assert.Equal(t, tt.partitioned, cookies[0].Partitioned)
		})
	}
}

func TestLoadAndSaveVaryOnUnmodifiedSession(t *testing.T) {
	e := echo.New()
	e.Use(LoadAndSave(newTestSessionManager()))
	e.GET("/", func(c *echo.Context) error { return c.String(http.StatusOK, "hi") })

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	assert.Contains(t, rec.Header().Values("Vary"), "Cookie")
	assert.Empty(t, rec.Result().Cookies())
}

type failingStore struct {
	*memstore.MemStore
	commits int
}

func (s *failingStore) Commit(string, []byte, time.Time) error {
	s.commits++
	return errors.New("disk full")
}

// Runs against a real server, because a recorder doesn't show what a client
// gets when nothing is written.
func TestLoadAndSaveCommitError(t *testing.T) {
	tests := []struct {
		name     string
		mw       []echo.MiddlewareFunc
		body     string
		wantBody string
	}{
		{name: "recover", body: "welcome", wantBody: "{\"message\":\"Internal Server Error\"}\n"},
		{name: "recover and gzip", mw: []echo.MiddlewareFunc{middleware.Gzip()}, body: "welcome"},
		{
			name: "recover and gzip, body flushed while compressing",
			mw:   []echo.MiddlewareFunc{middleware.Gzip()},
			body: strings.Repeat("welcome", 100_000),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm := newTestSessionManager()
			store := &failingStore{MemStore: memstore.NewWithCleanupInterval(0)}
			sm.Store = store

			e := echo.New()
			e.Use(middleware.Recover())
			e.Use(tt.mw...)
			e.Use(LoadAndSave(sm))
			e.GET("/", func(c *echo.Context) error {
				sm.Put(c.Request().Context(), "message", "hi")
				return c.String(http.StatusOK, tt.body)
			})

			srv := httptest.NewServer(e)
			defer srv.Close()

			res, err := http.Get(srv.URL)
			if !assert.NoError(t, err) {
				return
			}
			defer res.Body.Close()

			body, err := io.ReadAll(res.Body)
			assert.NoError(t, err)
			assert.Equal(t, http.StatusInternalServerError, res.StatusCode)
			assert.Equal(t, tt.wantBody, string(body))
			assert.Empty(t, res.Cookies())
			assert.Equal(t, 1, store.commits)
		})
	}
}

func TestLoadAndSaveCommitErrorKeepsErrorResponse(t *testing.T) {
	sm := newTestSessionManager()
	sm.Store = &failingStore{MemStore: memstore.NewWithCleanupInterval(0)}

	e := echo.New()
	e.Use(middleware.Recover(), middleware.Gzip(), LoadAndSave(sm))
	e.GET("/", func(c *echo.Context) error {
		sm.Put(c.Request().Context(), "message", "hi")
		if _, _, err := sm.Commit(c.Request().Context()); err != nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "try again")
		}
		return c.NoContent(http.StatusNoContent)
	})

	srv := httptest.NewServer(e)
	defer srv.Close()

	res, err := http.Get(srv.URL)
	if !assert.NoError(t, err) {
		return
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	assert.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
	assert.JSONEq(t, `{"message":"try again"}`, string(body))
	assert.Empty(t, res.Cookies())
}
