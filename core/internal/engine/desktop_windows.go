package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"

	"tailbox/internal/platform"
)

// revealPath opens a folder in File Explorer, or the folder holding a file
// with that file selected; a file is never launched.
func revealPath(_ context.Context, p string) error {
	line := `explorer.exe "` + p + `"`
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		line = `explorer.exe /select,"` + p + `"`
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line} // explorer parses /select,"..." itself
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // explorer.exe exits 1 even when it worked, so its status says nothing
	return nil
}

// pickScript prints the chosen folder as UTF-8 bytes, so a Korean path survives
// a console code page that is not UTF-8, and prints nothing on cancel.
//
// ponytail: FolderBrowserDialog is the old tree-style picker; the modern one
// (IFileOpenDialog with FOS_PICKFOLDERS) needs COM calls from Go.
const pickScript = `Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form -Property @{TopMost = $true}
$d = New-Object System.Windows.Forms.FolderBrowserDialog -Property @{Description = 'TailBox에서 쓸 폴더를 고르세요'; SelectedPath = $env:USERPROFILE}
if ($d.ShowDialog($owner) -eq 'OK') {
  $b = [Text.Encoding]::UTF8.GetBytes($d.SelectedPath)
  [Console]::OpenStandardOutput().Write($b, 0, $b.Length)
}`

// chooseFolder shows the folder dialog. "" with no error means the user cancelled.
func chooseFolder(ctx context.Context) (string, error) {
	var utf16le []byte
	for _, u := range utf16.Encode([]rune(pickScript)) {
		utf16le = binary.LittleEndian.AppendUint16(utf16le, u)
	}
	var stderr bytes.Buffer
	cmd := platform.Hide(exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-STA",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(utf16le)))
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New(strings.TrimSpace(stderr.String() + " " + err.Error()))
	}
	return strings.TrimSpace(string(out)), nil
}
