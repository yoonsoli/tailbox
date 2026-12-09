// Package webdist embeds the built web UI (web/ -> core/webdist) and serves it
// as a single-page app. scripts/build.sh replaces the other files here; this
// file must survive that copy.
package webdist

import (
	"bytes"
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed *
var files embed.FS

// Handler serves the UI. Unknown paths get index.html so client-side routes
// work. prefix is the path the UI is mounted under on its public URL ("" or
// "/tailbox"); index.html gets <base href="<prefix>/"> so relative asset and
// API URLs resolve whether or not the visitor typed the trailing slash.
func Handler(prefix string) http.Handler {
	index, _ := fs.ReadFile(files, "index.html")
	index = bytes.Replace(index, []byte("<head>"), []byte(`<head><base href="`+prefix+`/">`), 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if st, err := fs.Stat(files, name); name == "" || strings.HasSuffix(name, ".go") || err != nil || st.IsDir() {
			name = "index.html"
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if name == "index.html" {
			if index == nil {
				http.NotFound(w, r)
				return
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(index))
			return
		}
		f, err := files.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, _ := f.Stat()
		http.ServeContent(w, r, name, st.ModTime(), f.(io.ReadSeeker))
	})
}
