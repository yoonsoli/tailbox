package syncer

import (
	"slices"
	"strings"
	"testing"
	"time"

	"tailbox/internal/tree"
)

func fe(p string, size, mtime int64, ino uint64) tree.Entry {
	return tree.Entry{Path: p, Kind: tree.File, Size: size, Mtime: mtime, Ino: ino}
}
func de(p string, ino uint64) tree.Entry { return tree.Entry{Path: p, Kind: tree.Dir, Ino: ino} }

func tr(es ...tree.Entry) tree.Tree {
	t := tree.Tree{}
	for _, e := range es {
		t[e.Path] = e
	}
	return t
}

func remoteOf(es ...tree.Entry) tree.Tree {
	t := tree.Tree{}
	for _, e := range es {
		e.Ino += 1000
		t[e.Path] = e
	}
	return t
}

func synced(es ...tree.Entry) Base {
	b := Base{Entries: map[string]BaseEntry{}}
	for _, e := range es {
		r := e
		r.Ino += 1000
		b.Entries[e.Path] = BaseEntry{L: e, R: r}
	}
	return b
}

func show(ops []Op) []string {
	out := []string{}
	for _, op := range ops {
		s := string(op.Kind) + " " + op.Path
		if op.From != "" {
			s = string(op.Kind) + " " + op.From + " -> " + op.Path
		}
		out = append(out, s+" L="+tree.Cond(op.L)+" R="+tree.Cond(op.R))
	}
	return out
}

var planNow = time.Date(2026, 11, 8, 15, 30, 0, 0, time.UTC)

const conflictTag = " (conflict mac 2026-11-08 1530)"

func TestPlanRules(t *testing.T) {
	a := fe("a.txt", 3, 100, 1)
	a2 := fe("a.txt", 4, 200, 1)
	a3 := fe("a.txt", 5, 300, 1)
	cases := []struct {
		name   string
		l, r   tree.Tree
		b      Base
		opaque OpaqueSet
		same   map[string]bool
		want   []string
	}{
		{name: "unchanged on both sides does nothing",
			l: tr(a), r: remoteOf(a), b: synced(a), want: []string{}},
		{name: "local edit uploads over the listed remote",
			l: tr(a2), r: remoteOf(a), b: synced(a),
			want: []string{"upload a.txt L=f:4:200 R=f:3:100"}},
		{name: "local new file uploads to an absent remote",
			l: tr(a), r: tr(), b: synced(),
			want: []string{"upload a.txt L=f:3:100 R=absent"}},
		{name: "local new dir is created remotely",
			l: tr(de("d", 2)), r: tr(), b: synced(),
			want: []string{"mkdir_remote d L=dir R=absent"}},
		{name: "local delete trashes the unchanged remote file",
			l: tr(), r: remoteOf(a), b: synced(a),
			want: []string{"delete_remote a.txt L=absent R=f:3:100"}},
		{name: "local folder delete: files, then dirs deepest first",
			l:    tr(),
			r:    remoteOf(de("d", 2), fe("d/x", 1, 1, 3), de("d/e", 4), fe("d/e/y", 1, 1, 5)),
			b:    synced(de("d", 2), fe("d/x", 1, 1, 3), de("d/e", 4), fe("d/e/y", 1, 1, 5)),
			want: []string{"delete_remote d/e/y L=absent R=f:1:1", "delete_remote d/x L=absent R=f:1:1", "delete_remote d/e L=absent R=dir", "delete_remote d L=absent R=dir"}},
		{name: "remote edit downloads over the listed local",
			l: tr(a), r: remoteOf(a2), b: synced(a),
			want: []string{"download a.txt L=f:3:100 R=f:4:200"}},
		{name: "remote new file downloads to an absent local",
			l: tr(), r: remoteOf(a), b: synced(),
			want: []string{"download a.txt L=absent R=f:3:100"}},
		{name: "remote new dir is created locally",
			l: tr(), r: remoteOf(de("d", 2)), b: synced(),
			want: []string{"mkdir_local d L=absent R=dir"}},
		{name: "remote delete trashes the unchanged local file",
			l: tr(a), r: tr(), b: synced(a),
			want: []string{"delete_local a.txt L=f:3:100 R=absent"}},
		{name: "both changed the same way only records the base",
			l: tr(a2), r: remoteOf(a2), b: synced(a),
			want: []string{"record a.txt L=f:4:200 R=f:4:200"}},
		{name: "both deleted forgets the base entry",
			l: tr(), r: tr(), b: synced(a),
			want: []string{"record a.txt L=absent R=absent"}},
		{name: "both edited differently keeps the local file as a conflict copy",
			l: tr(a2), r: remoteOf(a3), b: synced(a),
			want: []string{
				"conflict_local a.txt -> a" + conflictTag + ".txt L=f:4:200 R=absent",
				"upload a" + conflictTag + ".txt L=f:4:200 R=absent",
				"download a.txt L=absent R=f:5:300"}},
		{name: "local edit against remote delete: the edit wins",
			l: tr(a2), r: tr(), b: synced(a),
			want: []string{"upload a.txt L=f:4:200 R=absent"}},
		{name: "local delete against remote edit: the edit wins",
			l: tr(), r: remoteOf(a2), b: synced(a),
			want: []string{"download a.txt L=absent R=f:4:200"}},
		{name: "first sync is a union with no deletes",
			l: tr(a, de("d", 2), fe("d/x", 1, 1, 3)), r: remoteOf(fe("b.txt", 2, 2, 4)), b: synced(),
			want: []string{"mkdir_remote d L=dir R=absent", "upload a.txt L=f:3:100 R=absent", "download b.txt L=absent R=f:2:2", "upload d/x L=f:1:1 R=absent"}},
		{name: "first sync with equal hashes adopts the remote mtime",
			l: tr(fe("p", 10, 100_000, 1)), r: remoteOf(fe("p", 10, 900_000, 1)), b: synced(), same: map[string]bool{"p": true},
			want: []string{"adopt p L=f:10:100000 R=f:10:900000"}},
		{name: "first sync with different hashes is a conflict",
			l: tr(fe("p", 10, 100_000, 1)), r: remoteOf(fe("p", 10, 900_000, 1)), b: synced(),
			want: []string{"conflict_local p -> p" + conflictTag + " L=f:10:100000 R=absent", "download p L=absent R=f:10:900000", "upload p" + conflictTag + " L=f:10:100000 R=absent"}},
		{name: "local file against remote dir: the dir wins, the file is kept",
			l: tr(fe("x", 1, 1, 1)), r: remoteOf(de("x", 2), fe("x/y", 1, 1, 3)), b: synced(),
			want: []string{
				"conflict_local x -> x" + conflictTag + " L=f:1:1 R=absent",
				"mkdir_local x L=absent R=dir",
				"upload x" + conflictTag + " L=f:1:1 R=absent",
				"download x/y L=absent R=f:1:1"}},
		{name: "local dir against remote file: the dir wins, the file is kept",
			l: tr(de("x", 2), fe("x/y", 1, 1, 3)), r: remoteOf(fe("x", 1, 1, 1)), b: synced(),
			want: []string{
				"conflict_remote x -> x" + conflictTag + " L=absent R=f:1:1",
				"mkdir_remote x L=dir R=absent",
				"download x" + conflictTag + " L=absent R=f:1:1",
				"upload x/y L=f:1:1 R=absent"}},
		{name: "local file rename with the same inode is one remote move",
			l: tr(fe("b.txt", 3, 100, 1)), r: remoteOf(a), b: synced(a),
			want: []string{"move_remote a.txt -> b.txt L=f:3:100 R=f:3:100"}},
		{name: "remote file rename with the same inode is one local move",
			l: tr(a), r: tree.Tree{"b.txt": fe("b.txt", 3, 100, 1001)}, b: synced(a),
			want: []string{"move_local a.txt -> b.txt L=f:3:100 R=f:3:100"}},
		{name: "same size and mtime but a new inode is a delete plus a create",
			l: tr(fe("b.txt", 3, 100, 7)), r: remoteOf(a), b: synced(a),
			want: []string{"upload b.txt L=f:3:100 R=absent", "delete_remote a.txt L=absent R=f:3:100"}},
		{name: "two new paths sharing the inode (hard links) are not a move",
			l: tr(fe("b", 3, 100, 1), fe("c", 3, 100, 1)), r: remoteOf(fe("a", 3, 100, 1)), b: synced(fe("a", 3, 100, 1)),
			want: []string{"upload b L=f:3:100 R=absent", "upload c L=f:3:100 R=absent", "delete_remote a L=absent R=f:3:100"}},
		{name: "dir rename is one move and its children are not re-sent",
			l:    tr(de("e", 2), fe("e/x", 1, 1, 3), fe("e/y", 1, 1, 4)),
			r:    remoteOf(de("d", 2), fe("d/x", 1, 1, 3), fe("d/y", 1, 1, 4)),
			b:    synced(de("d", 2), fe("d/x", 1, 1, 3), fe("d/y", 1, 1, 4)),
			want: []string{"move_remote d -> e L=dir R=dir"}},
		{name: "after a dir move children compare under the new prefix",
			l: tr(de("e", 2), fe("e/x", 9, 9, 3), fe("e/y", 1, 1, 4), de("e/sub", 5)),
			r: remoteOf(de("d", 2), fe("d/x", 1, 1, 3), fe("d/y", 1, 1, 4), fe("d/z", 1, 1, 6)),
			b: synced(de("d", 2), fe("d/x", 1, 1, 3), fe("d/y", 1, 1, 4)),
			want: []string{
				"move_remote d -> e L=dir R=dir",
				"mkdir_remote e/sub L=dir R=absent",
				"upload e/x L=f:9:9 R=f:1:1",
				"download e/z L=absent R=f:1:1"}},
		{name: "a file moved out of a renamed dir is found on the next pass",
			l:    tr(de("e", 2), fe("y", 1, 1, 3)),
			r:    remoteOf(de("d", 2), fe("d/x", 1, 1, 3)),
			b:    synced(de("d", 2), fe("d/x", 1, 1, 3)),
			want: []string{"move_remote d -> e L=dir R=dir", "move_remote e/x -> y L=f:1:1 R=f:1:1"}},
		{name: "opaque subtree gets no op even though its children look deleted",
			l: tr(de("o", 2)), r: remoteOf(de("o", 2), fe("o/x", 1, 1, 3)), b: synced(de("o", 2), fe("o/x", 1, 1, 3)),
			opaque: OpaqueSet{"o": true}, want: []string{}},
		{name: "an unreadable root is opaque everywhere",
			l: tr(), r: remoteOf(a, de("d", 2)), b: synced(a, de("d", 2)),
			opaque: OpaqueSet{"": true}, want: []string{}},
		{name: "a dir holding an opaque child is not deleted",
			l: tr(), r: remoteOf(de("d", 2), fe("d/x", 1, 1, 3)), b: synced(de("d", 2), fe("d/x", 1, 1, 3), de("d/locked", 4)),
			opaque: OpaqueSet{"d/locked": true},
			want:   []string{"delete_remote d/x L=absent R=f:1:1"}},
		{name: "case-fold collisions in the opaque set are left alone",
			l: tr(), r: remoteOf(fe("A.txt", 1, 1, 1), fe("a.txt", 2, 2, 2)), b: synced(),
			opaque: OpaqueSet{"A.txt": true, "a.txt": true}, want: []string{}},
		{name: "locally deleted folder with a new remote file keeps the folder",
			l: tr(), r: remoteOf(de("F", 2), fe("F/old", 1, 1, 3), fe("F/new", 2, 2, 4)), b: synced(de("F", 2), fe("F/old", 1, 1, 3)),
			want: []string{"download F/new L=absent R=f:2:2", "delete_remote F/old L=absent R=f:1:1"}},
		{name: "remotely deleted folder with a new local file keeps the folder",
			l: tr(de("F", 2), fe("F/old", 1, 1, 3), fe("F/new", 2, 2, 4)), r: tr(), b: synced(de("F", 2), fe("F/old", 1, 1, 3)),
			want: []string{"upload F/new L=f:2:2 R=absent", "delete_local F/old L=f:1:1 R=absent"}},
		{name: "a local dir replacing a file trashes the file before creating the dir",
			l: tr(de("t", 9), fe("t/c", 1, 1, 3)), r: remoteOf(fe("t", 5, 5, 2)), b: synced(fe("t", 5, 5, 2)),
			want: []string{"delete_remote t L=absent R=f:5:5", "mkdir_remote t L=dir R=absent", "upload t/c L=f:1:1 R=absent"}},
		{name: "a local file replacing a dir lands after the emptied dir is gone",
			l: tr(fe("t", 5, 5, 9)), r: remoteOf(de("t", 2), fe("t/c", 1, 1, 3)), b: synced(de("t", 2), fe("t/c", 1, 1, 3)),
			want: []string{"delete_remote t/c L=absent R=f:1:1", "delete_remote t L=absent R=dir", "upload t L=f:5:5 R=absent"}},
		{name: "a local file replacing a dir that gained a remote file: the dir wins",
			l: tr(fe("t", 5, 5, 9)), r: remoteOf(de("t", 2), fe("t/c", 1, 1, 3), fe("t/new", 2, 2, 4)), b: synced(de("t", 2), fe("t/c", 1, 1, 3)),
			want: []string{
				"conflict_local t -> t" + conflictTag + " L=f:5:5 R=absent",
				"mkdir_local t L=absent R=dir",
				"upload t" + conflictTag + " L=f:5:5 R=absent",
				"download t/new L=absent R=f:2:2",
				"delete_remote t/c L=absent R=f:1:1"}},
		{name: "a changed inode on an unchanged path refreshes the base only",
			l: tr(a), r: tree.Tree{"a.txt": fe("a.txt", 3, 100, 77)}, b: synced(a),
			want: []string{"record a.txt L=f:3:100 R=f:3:100"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := show(Plan(c.l, c.r, c.b, c.opaque, PlanOpts{Host: "mac", Now: planNow, SameContent: c.same}))
			if !slices.Equal(got, c.want) {
				t.Errorf("Plan:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(c.want, "\n      "))
			}
		})
	}
}

func TestPlanDoesNotMutateInputs(t *testing.T) {
	l := tr(de("e", 2), fe("e/x", 1, 1, 3))
	r := remoteOf(de("d", 2), fe("d/x", 1, 1, 3))
	b := synced(de("d", 2), fe("d/x", 1, 1, 3))
	Plan(l, r, b, nil, PlanOpts{})
	if _, ok := r["d/x"]; !ok || len(b.Entries) != 2 || b.Entries["d/x"].L.Path != "d/x" {
		t.Fatalf("Plan rewrote its inputs: r=%v b=%v", r, b.Entries)
	}
}

func TestHashCandidates(t *testing.T) {
	l := tr(fe("same-size", 10, 1, 1), fe("equal", 10, 5, 2), fe("bigger", 11, 1, 3), fe("based", 10, 1, 4), fe("hidden/x", 10, 1, 5))
	r := remoteOf(fe("same-size", 10, 2000, 1), fe("equal", 10, 5, 2), fe("bigger", 12, 1, 3), fe("based", 10, 2000, 4), fe("hidden/x", 10, 2, 5))
	got := HashCandidates(l, r, synced(fe("based", 10, 0, 4)), OpaqueSet{"hidden": true})
	if !slices.Equal(got, []string{"same-size"}) {
		t.Fatalf("HashCandidates = %v, want only the no-base, same-size, different-mtime pair", got)
	}
}

func TestConflictNameSkipsTakenNames(t *testing.T) {
	taken := map[string]bool{"d/r.tar" + conflictTag + ".gz": true}
	got := conflictName("d/r.tar.gz", "mac", planNow, func(c string) bool { return taken[c] }, nil)
	if want := "d/r.tar (conflict mac 2026-11-08 1530 2).gz"; got != want {
		t.Fatalf("conflictName = %q, want %q", got, want)
	}
	if got := conflictName(".bashrc", "", planNow, func(string) bool { return false }, nil); got != ".bashrc (conflict 2026-11-08 1530)" {
		t.Fatalf("dotfile conflict name = %q", got)
	}
}
