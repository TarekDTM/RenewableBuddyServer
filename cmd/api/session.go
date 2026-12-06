package main

import (
	"net/http"
	"time"
)

// Browser sessions. The web app and the admin dashboard sign in with
// {"session": "cookie"}: the API then keeps the authentication token in an
// httpOnly cookie that page scripts can't read, instead of returning it.
// Other clients (devices' owners' scripts, Swagger UI, the simulator) keep
// using "Authorization: Bearer <token>".
//
// The cookie is SameSite=Strict, so browsers only send it with requests
// from the same site (localhost:3000 and localhost:4000 are the same site;
// so are app.example.com and api.example.com). Requests that change data
// and are authenticated by the cookie must also come from a trusted origin
// (see checkCookieOrigin), as a second line against cross-site requests.
const sessionCookie = "rb_session"

func (app *application) setSessionCookie(w http.ResponseWriter, token string, expiry time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expiry,
		MaxAge:   int(time.Until(expiry).Seconds()),
		HttpOnly: true,
		Secure:   app.config.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (app *application) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   app.config.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

// sessionToken is the token in the session cookie, or "".
func sessionToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// cookieOriginAllowed reports whether a request authenticated by the
// session cookie may change data: safe methods always may; others need an
// Origin header that is a trusted origin. Browsers send Origin on every
// cross-origin request and on same-origin POST, PUT, PATCH and DELETE.
func (app *application) cookieOriginAllowed(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	for _, o := range app.config.cors.trustedOrigins {
		if origin == o {
			return true
		}
	}
	return false
}
