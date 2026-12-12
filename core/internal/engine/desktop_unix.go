//go:build !windows

package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// revealPath opens a folder in Finder; anything else (a file, an .app) is only
// revealed, never launched.
func revealPath(ctx context.Context, p string) error {
	args := []string{"-R", p}
	if st, err := os.Stat(p); err == nil && st.IsDir() && !strings.HasSuffix(p, ".app") {
		args = []string{p}
	}
	return exec.CommandContext(ctx, "open", args...).Run()
}

// chooseFolder shows the native folder dialog. "" with no error means the user cancelled.
func chooseFolder(ctx context.Context) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "osascript", "-e", "activate",
		"-e", `POSIX path of (choose folder with prompt "TailBox에서 쓸 폴더를 고르세요" default location (path to home folder))`)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") { // User canceled.
			return "", nil
		}
		return "", errors.New(strings.TrimSpace(stderr.String()))
	}
	p := strings.TrimSpace(string(out))
	if p != "/" {
		p = strings.TrimSuffix(p, "/")
	}
	return p, nil
}
