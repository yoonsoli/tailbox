package remote

import (
	"errors"
	"testing"
)

func TestParseSpec(t *testing.T) {
	for in, want := range map[string]Spec{
		"mltk:/root/tailbox-test":                  {Kind: "ssh", Host: "mltk", Path: "/root/tailbox-test"},
		"root@100.64.0.10:/data":                   {Kind: "ssh", Host: "100.64.0.10", User: "root", Path: "/data"},
		"mltk:":                                    {Kind: "ssh", Host: "mltk", Path: ""},
		"mltk:~/x":                                 {Kind: "ssh", Host: "mltk", Path: "~/x"},
		"ssh://root@100.64.0.10:2222/root/d":       {Kind: "ssh", Host: "100.64.0.10", Port: 2222, User: "root", Path: "/root/d"},
		"ssh://mltk/root/d":                        {Kind: "ssh", Host: "mltk", Path: "/root/d"},
		"[fd7a:115c:a1e0::10]:/srv":                {Kind: "ssh", Host: "fd7a:115c:a1e0::10", Path: "/srv"},
		"https://imac.tailnet.ts.net:10443":        {Kind: "tailscale", URL: "https://imac.tailnet.ts.net:10443", Path: "/"},
		"https://imac.tailnet.ts.net:10443/Photos": {Kind: "tailscale", URL: "https://imac.tailnet.ts.net:10443", Path: "/Photos"},
	} {
		got, err := ParseSpec(in)
		if err != nil || got != want {
			t.Errorf("ParseSpec(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"just-a-word", "./local:dir", "ssh://", "https://"} {
		if _, err := ParseSpec(bad); err == nil {
			t.Errorf("ParseSpec(%q) must fail", bad)
		}
	}
	if r := rootOf(Spec{Path: "~/data"}); r != "data" {
		t.Errorf("~/ paths are relative to the login home: %q", r)
	}
}

func TestSSHArgsAndQuoting(t *testing.T) {
	args := Spec{Host: "h", Port: 2222, User: "u", IdentityFile: "/k"}.sshArgs("-C")
	want := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "StrictHostKeyChecking=accept-new",
		"-p", "2222", "-l", "u", "-i", "/k", "-o", "IdentitiesOnly=yes", "-C", "--", "h"}
	if len(args) != len(want) {
		t.Fatalf("args %v", args)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args %v, want %v", args, want)
		}
	}
	if q := shq("it's here"); q != `'it'\''s here'` {
		t.Errorf("shq: %s", q)
	}
}

func TestClassify(t *testing.T) {
	for stderr, kind := range map[string]string{
		"ssh: Could not resolve hostname nope: nodename nor servname provided":                                                     "dns",
		"ssh: connect to host 100.1.1.1 port 22: Operation timed out":                                                              "unreachable",
		"ssh: connect to host 1.2.3.4 port 22: Connection refused":                                                                 "refused",
		"root@h: Permission denied (publickey).":                                                                                   "auth",
		"@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@":                                                                 "hostkey",
		"channel 2: open failed: connect failed: No such file or directory\ntailbox serve: lstat /nope: no such file or directory": "root",
		"something odd": "failed",
	} {
		if got := Classify(stderr, errors.New("exit status 255")); got.Kind != kind || got.Hint == "" {
			t.Errorf("Classify(%q) = %s, want %s", stderr, got.Kind, kind)
		}
	}
	if d := Classify("channel 2: open failed: connect failed: x\ntailbox serve: open /x: permission denied", nil).Detail; d != "tailbox serve: open /x: permission denied" {
		t.Errorf("root detail should be the helper's line: %q", d)
	}
}
