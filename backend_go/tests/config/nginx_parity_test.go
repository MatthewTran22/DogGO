package config

// nginx/nginx.conf (staging/prod) and nginx/nginx.local.conf (Docker Compose)
// are maintained by hand. In April the /auth/ proxy buffers were added to the
// local file only, so Google sign-in returned 502 on staging while working
// locally. These tests fail when the two files disagree on settings that
// change behaviour behind the proxy, in any location both define and at the
// top level:
//
//	proxy_*, gzip*, keepalive, limit_req*, and server lines inside upstreams
//
// Server-level differences (listen, ssl_*, server_name, redirects) are
// expected and ignored. CI runs the Go job when nginx/** changes.

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	comparedDirective = regexp.MustCompile(`^(proxy_\w+|gzip\w*|keepalive|limit_req\w*|server)\b`)
	namedBlock        = regexp.MustCompile(`^(location|upstream)\s+(.+?)\s*\{$`)
)

// nginxScopes maps each scope ("top", "upstream <name>", "location <match>")
// to the compared directives it contains (whitespace-normalised, with counts).
func nginxScopes(config string) map[string]map[string]int {
	scopes := map[string]map[string]int{}
	var stack []string // "" for blocks not compared by name (server, map, *_by_lua_block)
	sc := bufio.NewScanner(strings.NewReader(config))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case namedBlock.MatchString(line):
			m := namedBlock.FindStringSubmatch(line)
			stack = append(stack, m[1]+" "+strings.Join(strings.Fields(m[2]), " "))
			continue
		case strings.HasSuffix(line, "{"):
			stack = append(stack, "")
			continue
		case line == "}":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}

		scope := ""
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i] != "" {
				scope = stack[i]
				break
			}
		}
		if scope == "" {
			if len(stack) > 0 {
				continue // directly inside server {} or another unnamed block
			}
			scope = "top"
		}
		directive := strings.Join(strings.Fields(strings.TrimSuffix(line, ";")), " ")
		if !comparedDirective.MatchString(directive) || (scope == "top" && strings.HasPrefix(directive, "server")) {
			continue
		}
		if scopes[scope] == nil {
			scopes[scope] = map[string]int{}
		}
		scopes[scope][directive]++
	}
	return scopes
}

// nginxDrift lists the compared settings that differ between the two configs.
func nginxDrift(deployed, local string) []string {
	d, l := nginxScopes(deployed), nginxScopes(local)
	var problems []string
	shared := map[string]bool{"top": true}
	for s := range d {
		if _, ok := l[s]; ok {
			shared[s] = true
		}
	}
	for scope := range shared {
		for directive, n := range d[scope] {
			if l[scope][directive] < n {
				problems = append(problems, fmt.Sprintf("%s: %q is only in nginx.conf", scope, directive))
			}
		}
		for directive, n := range l[scope] {
			if d[scope][directive] < n {
				problems = append(problems, fmt.Sprintf("%s: %q is only in nginx.local.conf", scope, directive))
			}
		}
	}
	for _, pair := range []struct {
		from, other map[string]map[string]int
		file        string
	}{{d, l, "nginx.conf"}, {l, d, "nginx.local.conf"}} {
		for scope := range pair.from {
			if _, ok := pair.other[scope]; !ok && strings.HasPrefix(scope, "upstream") {
				problems = append(problems, fmt.Sprintf("%s: defined only in %s", scope, pair.file))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

func readNginxConfig(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "nginx", name)) // backend_go/tests/config -> repo root
	require.NoError(t, err)
	return string(b)
}

func TestNginxConfigsAgree(t *testing.T) {
	problems := nginxDrift(readNginxConfig(t, "nginx.conf"), readNginxConfig(t, "nginx.local.conf"))
	assert.Empty(t, problems, "nginx.conf and nginx.local.conf have drifted apart; apply the same change to both:\n  %s",
		strings.Join(problems, "\n  "))

	// Guard against the check silently comparing nothing.
	scopes := nginxScopes(readNginxConfig(t, "nginx.conf"))
	for _, s := range []string{"top", "upstream watchemgo_app", "location /auth/", "location /api/"} {
		assert.NotEmpty(t, scopes[s], "expected compared settings in %s", s)
	}
}

func TestNginxDriftDetection(t *testing.T) {
	base := `
gzip on;
upstream watchemgo_app {
    server watchemgo:8080;
    keepalive 32;
}
server {
    listen 443 ssl;
    server_name doggo.ink;
    location /auth/ {
        proxy_pass http://watchemgo_app;
        proxy_buffer_size 16k;
        access_by_lua_block {
            local t = { a = 1 }
        }
    }
}`
	t.Run("identical configs agree, even with different server-level settings", func(t *testing.T) {
		local := strings.Replace(strings.Replace(base, "listen 443 ssl;", "listen 80;", 1), "server_name doggo.ink;", "", 1)
		assert.Empty(t, nginxDrift(base, local))
	})
	t.Run("a location setting in one file only (the /auth/ 502)", func(t *testing.T) {
		deployed := strings.Replace(base, "proxy_buffer_size 16k;", "", 1)
		assert.Equal(t, []string{`location /auth/: "proxy_buffer_size 16k" is only in nginx.local.conf`}, nginxDrift(deployed, base))
	})
	t.Run("a top-level setting in one file only", func(t *testing.T) {
		local := strings.Replace(base, "gzip on;", "", 1)
		assert.Equal(t, []string{`top: "gzip on" is only in nginx.conf`}, nginxDrift(base, local))
	})
	t.Run("an upstream in one file only", func(t *testing.T) {
		local := strings.Replace(base, "upstream watchemgo_app {", "upstream other {", 1)
		problems := nginxDrift(base, local)
		assert.Contains(t, problems, "upstream watchemgo_app: defined only in nginx.conf")
		assert.Contains(t, problems, "upstream other: defined only in nginx.local.conf")
	})
	t.Run("braces inside Lua blocks don't confuse scoping", func(t *testing.T) {
		assert.Equal(t, map[string]int{"proxy_pass http://watchemgo_app": 1, "proxy_buffer_size 16k": 1},
			nginxScopes(base)["location /auth/"])
	})
}
