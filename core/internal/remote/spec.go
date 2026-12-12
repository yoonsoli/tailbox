package remote

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"tailbox/internal/tree"
)

// Spec says how to reach a drive server and which folder is the root. Its JSON
// form is the engine API's RemoteSpec (DESIGN.md).
type Spec struct {
	Kind         string `json:"kind"` // "ssh" | "tailscale"
	Host         string `json:"host,omitempty"`
	Port         int    `json:"port,omitempty"`
	User         string `json:"user,omitempty"`
	IdentityFile string `json:"identityFile,omitempty"`
	URL          string `json:"url,omitempty"`
	Path         string `json:"path"`
	// ReadOnly starts an SSH helper that writes nothing and needs no id
	// (folder picker, size estimate, ls, get).
	ReadOnly bool `json:"-"`
	// Token is the bearer token of a plain `tailbox serve` reached by URL;
	// tailscale serve identifies callers itself and needs none.
	Token string `json:"-"`
}

// ParseSpec reads the CLI's REMOTE forms:
//
//	ssh://[user@]host[:port]/abs/path
//	[user@]host:path              (scp style, host may be an ~/.ssh/config alias)
//	https://peer.tailnet.ts.net:10443[/path]
func ParseSpec(s string) (Spec, error) {
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return Spec{}, fmt.Errorf("bad share URL %q", s)
		}
		p := u.Path
		if p == "" {
			p = "/"
		}
		return Spec{Kind: "tailscale", URL: u.Scheme + "://" + u.Host, Path: p}, nil
	}
	if strings.HasPrefix(s, "ssh://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return Spec{}, fmt.Errorf("bad ssh URL %q", s)
		}
		sp := Spec{Kind: "ssh", Host: u.Hostname(), User: u.User.Username(), Path: u.Path}
		if u.Port() != "" {
			if sp.Port, err = strconv.Atoi(u.Port()); err != nil {
				return Spec{}, fmt.Errorf("bad port in %q", s)
			}
		}
		return sp, nil
	}
	hostPart, p, ok := cutHost(s)
	if !ok || hostPart == "" {
		return Spec{}, fmt.Errorf("%q is not a remote (want host:/path, ssh://host/path, or https://peer:10443)", s)
	}
	sp := Spec{Kind: "ssh", Host: hostPart, Path: p}
	if user, host, ok := strings.Cut(hostPart, "@"); ok {
		sp.User, sp.Host = user, host
	}
	return sp, nil
}

func cutHost(s string) (host, p string, ok bool) {
	if i := strings.Index(s, "]:"); strings.Contains(s, "[") && i > 0 {
		h := strings.Replace(s[:i+1], "[", "", 1)
		return strings.TrimSuffix(h, "]"), s[i+2:], true
	}
	host, p, ok = strings.Cut(s, ":")
	if strings.ContainsAny(host, "/") {
		return "", "", false
	}
	return host, p, ok
}

func (s Spec) String() string {
	switch s.Kind {
	case "tailscale":
		return strings.TrimSuffix(s.URL, "/") + "/" + strings.TrimPrefix(s.Path, "/")
	case "ssh":
		h := s.Host
		if s.User != "" {
			h = s.User + "@" + h
		}
		if s.Port != 0 {
			return "ssh://" + h + ":" + strconv.Itoa(s.Port) + "/" + strings.TrimPrefix(s.Path, "/")
		}
		return h + ":" + s.Path
	}
	return s.Kind + ":?"
}

// Connect opens the transport the spec names. helperDir holds the helpers
// uploaded to SSH hosts ("" = next to this executable).
func Connect(ctx context.Context, s Spec, helperDir string) (Remote, error) {
	switch s.Kind {
	case "ssh":
		return SSH(ctx, s, helperDir)
	case "tailscale":
		return HTTP(strings.TrimSuffix(s.URL, "/")+"/"+strings.TrimPrefix(s.Path, "/"), s.Token)
	}
	return nil, fmt.Errorf("unknown remote kind %q", s.Kind)
}

// EnsureRoot creates the remote root folder if it is missing. Only a new drive
// or a first `tailbox sync` calls it; a reconnect never does, so a vanished
// root stays an error instead of becoming a fresh empty folder.
func EnsureRoot(ctx context.Context, s Spec) error {
	switch s.Kind {
	case "ssh":
		_, err := runSSH(ctx, s, nil, "mkdir -p "+shq(rootOf(s)))
		return err
	case "tailscale":
		p, err := tree.Clean(s.Path)
		if err != nil || p == "" {
			return err
		}
		c, err := HTTP(s.URL, s.Token)
		if err != nil {
			return err
		}
		defer c.Close()
		return c.Mkdir(ctx, p)
	}
	return fmt.Errorf("unknown remote kind %q", s.Kind)
}

func rootOf(s Spec) string {
	switch {
	case s.Path == "" || s.Path == "~":
		return "."
	case strings.HasPrefix(s.Path, "~/"):
		return s.Path[2:]
	}
	return s.Path
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
