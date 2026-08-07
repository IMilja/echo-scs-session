package session

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/labstack/echo/v5"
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
