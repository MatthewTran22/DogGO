// Test-only session issuer. Uses only the isolated E2E stack's public test key.
package main

import (
	"fmt"
	"github.com/gorilla/sessions"
	"github.com/markbates/goth/gothic"
	"net/http/httptest"
	"os"
	"watchemgo/auth"
)

func main() {
	gothic.Store = sessions.NewCookieStore([]byte("doggo-recovery-test-secret-only"))
	w := httptest.NewRecorder()
	_, err := auth.SaveSession(httptest.NewRequest("GET", "http://localhost/", nil), w, auth.SessionUser{UserID: os.Args[1], Email: "owner@recovery.test", Name: "Recovery Test"})
	if err != nil {
		panic(err)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "watchemgo_user" {
			fmt.Print(c.Name + "=" + c.Value)
		}
	}
}
