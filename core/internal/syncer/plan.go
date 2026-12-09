package syncer

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"tailbox/internal/tree"
)

type OpKind string

const (
	Upload         OpKind = "upload"          // send local L to Path; the remote must still be R
	Download       OpKind = "download"        // fetch remote R to Path; the local must still be L
	MkdirLocal     OpKind = "mkdir_local"     // R is the remote dir
	MkdirRemote    OpKind = "mkdir_remote"    // L is the local dir
	MoveLocal      OpKind = "move_local"      // rename local From to Path; L is the entry at From
	MoveRemote     OpKind = "move_remote"     // rename remote From to Path; R is the entry at From
	ConflictLocal  OpKind = "conflict_local"  // rename local file From to the conflict name Path
	ConflictRemote OpKind = "conflict_remote" // rename remote file From to the conflict name Path
	DeleteLocal    OpKind = "delete_local"    // trash local L; a dir only if empty
	DeleteRemote   OpKind = "delete_remote"   // trash remote R; a dir only if empty
	Adopt          OpKind = "adopt"           // first sync, equal hashes: set the local mtime to R's
	Record         OpKind = "record"          // base only; L and R both nil forgets the path
)

// Op is one step of a plan. L and R are the local and remote entries the step
// assumes (nil means absent), each with the Path where it is. The executor
// refuses a step whose side no longer matches, and records L and R in the base.
type Op struct {
	Kind OpKind
	Path string
	From string
	L, R *tree.Entry
}

func (o Op) String() string {
	if o.From != "" {
		return fmt.Sprintf("%s %s -> %s", o.Kind, o.From, o.Path)
	}
	return fmt.Sprintf("%s %s", o.Kind, o.Path)
}

// OpaqueSet holds paths that get no op at or under them. Their base entries stay.
type OpaqueSet map[string]bool

func (o OpaqueSet) Covers(p string) bool {
	if o[""] {
		return true
	}
	for {
		if o[p] {
			return true
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return false
		}
		p = p[:i]
	}
}

type PlanOpts struct {
	Host string    // conflict copy names
	Now  time.Time // conflict copy names
	// SameContent marks first-sync file pairs (no base, same size) whose sha256 matched.
	SameContent map[string]bool
}

// HashCandidates lists the first-sync file pairs whose content must be compared
// before Plan can tell an existing copy from a conflict.
func HashCandidates(local, remote tree.Tree, base Base, opaque OpaqueSet) []string {
	var out []string
	for k, l := range local {
		r, ok := remote[k]
		if !ok || l.Kind != tree.File || r.Kind != tree.File || l.Size != r.Size || tree.Same(l, r) {
			continue
		}
		if _, ok := base.Entries[k]; ok || opaque.Covers(k) {
			continue
		}
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Execution order. Moves run first so creates under a moved dir land in it.
const (
	bRecord = iota
	bMove
	bConflict // conflict renames, and file deletes a new dir replaces
	bMkdir    // parents first
	bTransfer
	bFileDelete
	bDirDelete   // deepest first
	bReplacedDir // creates at a path whose dir was just deleted
	nBuckets
)

type planner struct {
	l, r   tree.Tree
	b      map[string]BaseEntry
	opaque OpaqueSet
	opts   PlanOpts
	out    [nBuckets][]Op
	taken  map[string]bool
}

// Plan derives the ops that bring local and remote into agreement, from the
// current trees and the base alone (DESIGN.md "Sync algorithm"). It does no I/O
// and returns ops in execution order.
func Plan(local, remote tree.Tree, base Base, opaque OpaqueSet, opts PlanOpts) []Op {
	p := &planner{
		l: cloneOr(local), r: cloneOr(remote), b: cloneOr(base.Entries),
		opaque: cloneOr(opaque), opts: opts, taken: map[string]bool{},
	}
	p.moves()
	keys := map[string]bool{}
	for _, m := range []map[string]tree.Entry{p.l, p.r} {
		for k := range m {
			keys[k] = true
		}
	}
	for k := range p.b {
		keys[k] = true
	}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if !p.opaque.Covers(k) {
			p.decide(k)
		}
	}
	p.keepDirs()
	slices.Reverse(p.out[bDirDelete])
	var ops []Op
	for _, b := range p.out {
		ops = append(ops, b...)
	}
	return ops
}

func cloneOr[M ~map[K]V, K comparable, V any](m M) M {
	if m == nil {
		return M{}
	}
	return maps.Clone(m)
}

func get(t tree.Tree, k string) *tree.Entry {
	if e, ok := t[k]; ok {
		return &e
	}
	return nil
}

func ptr(e tree.Entry) *tree.Entry { return &e }

func changed(cur, base *tree.Entry) bool {
	if base == nil || cur == nil {
		return base != cur
	}
	return !tree.Same(*cur, *base)
}

func (p *planner) add(b int, op Op) { p.out[b] = append(p.out[b], op) }

func (p *planner) decide(k string) {
	l, r := get(p.l, k), get(p.r, k)
	be, inBase := p.b[k]
	var bl, br *tree.Entry
	if inBase {
		bl, br = &be.L, &be.R
	}
	lc, rc := changed(l, bl), changed(r, br)
	switch {
	case !lc && !rc:
		if inBase && (l.Ino != bl.Ino || r.Ino != br.Ino) {
			p.add(bRecord, Op{Kind: Record, Path: k, L: l, R: r}) // keep inodes fresh for move pairing
		}
	case lc && !rc:
		p.carry(push, k, l, r)
	case rc && !lc:
		p.carry(pull, k, r, l)
	default:
		p.both(k, l, r, inBase)
	}
}

type flow struct {
	transfer, mkdir, del OpKind
	toRemote             bool
}

var (
	push = flow{Upload, MkdirRemote, DeleteRemote, true}
	pull = flow{Download, MkdirLocal, DeleteLocal, false}
)

func (f flow) op(kind OpKind, k string, src, dst *tree.Entry) Op {
	if f.toRemote {
		return Op{Kind: kind, Path: k, L: src, R: dst}
	}
	return Op{Kind: kind, Path: k, L: dst, R: src}
}

func (p *planner) carry(f flow, k string, src, dst *tree.Entry) {
	switch {
	case src == nil:
		p.del(f, k, dst)
	case dst == nil || src.Kind == tree.File && dst.Kind == tree.File:
		p.create(f, k, src, dst)
	case src.Kind == tree.Dir: // a new dir replaced the file: the file goes first
		p.add(bConflict, f.op(f.del, k, nil, dst))
		p.add(bMkdir, f.op(f.mkdir, k, src, nil))
	default: // a file replaced the dir: it lands once the emptied dir is gone
		p.add(bDirDelete, f.op(f.del, k, nil, dst))
		p.add(bReplacedDir, f.op(f.transfer, k, src, nil))
	}
}

func (p *planner) create(f flow, k string, src, dst *tree.Entry) {
	if src.Kind == tree.File {
		p.add(bTransfer, f.op(f.transfer, k, src, dst))
	} else {
		p.add(bMkdir, f.op(f.mkdir, k, src, nil))
	}
}

func (p *planner) del(f flow, k string, dst *tree.Entry) {
	b := bFileDelete
	if dst.Kind == tree.Dir {
		b = bDirDelete
	}
	p.add(b, f.op(f.del, k, nil, dst))
}

func (p *planner) both(k string, l, r *tree.Entry, inBase bool) {
	switch {
	case l == nil && r == nil:
		p.add(bRecord, Op{Kind: Record, Path: k})
	case l == nil: // deleted here, edited there: the edit wins
		p.create(pull, k, r, nil)
	case r == nil:
		p.create(push, k, l, nil)
	case tree.Same(*l, *r):
		p.add(bRecord, Op{Kind: Record, Path: k, L: l, R: r})
	case l.Kind == tree.File && r.Kind == tree.File && !inBase && p.opts.SameContent[k]:
		p.add(bTransfer, Op{Kind: Adopt, Path: k, L: l, R: r})
	case l.Kind == tree.File: // the local file yields: to a remote file, or to a remote dir
		c := p.conflictName(k)
		p.add(bConflict, Op{Kind: ConflictLocal, From: k, Path: c, L: l})
		p.add(bTransfer, Op{Kind: Upload, Path: c, L: ptr(entryAt(*l, c))})
		p.create(pull, k, r, nil)
	default: // a local dir wins over the remote file
		c := p.conflictName(k)
		p.add(bConflict, Op{Kind: ConflictRemote, From: k, Path: c, R: r})
		p.add(bTransfer, Op{Kind: Download, Path: c, R: ptr(entryAt(*r, c))})
		p.add(bMkdir, Op{Kind: MkdirRemote, Path: k, L: l})
	}
}

func (p *planner) conflictName(k string) string {
	return conflictName(k, p.opts.Host, p.opts.Now, func(c string) bool {
		_, l := p.l[c]
		_, r := p.r[c]
		_, b := p.b[c]
		return l || r || b || p.taken[c]
	}, p.taken)
}

// conflictName returns "dir/name (conflict host 2006-01-02 1504).ext", numbered past any taken name.
func conflictName(k, host string, now time.Time, taken func(string) bool, claim map[string]bool) string {
	dir, name := path.Split(k)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem, ext = name, ""
	}
	tag := "conflict " + strings.TrimSpace(strings.ReplaceAll(host, "/", "-")+" "+now.Format("2006-01-02 1504"))
	for i := 1; ; i++ {
		t := tag
		if i > 1 {
			t += fmt.Sprintf(" %d", i)
		}
		c := dir + stem + " (" + t + ")" + ext
		if !taken(c) {
			if claim != nil {
				claim[c] = true
			}
			return c
		}
	}
}

// keepDirs drops each dir delete whose dir still holds something on that side
// after the plan (a new file, an opaque path, a kept child). A dir that a file
// replaced on the other side then becomes a file-vs-dir conflict: the dir wins.
func (p *planner) keepDirs() {
	gone := map[OpKind]map[string]bool{DeleteLocal: {}, DeleteRemote: {}}
	for _, b := range p.out {
		for _, op := range b {
			if m := gone[op.Kind]; m != nil {
				m[op.Path] = true
			}
		}
	}
	keptOn := func(t tree.Tree, del OpKind, creates ...OpKind) map[string]bool {
		kept := map[string]bool{}
		mark := func(k string) {
			for i := strings.LastIndexByte(k, '/'); i >= 0 && !kept[k[:i]]; i = strings.LastIndexByte(k, '/') {
				k = k[:i]
				kept[k] = true
			}
		}
		for k := range t {
			if !gone[del][k] {
				mark(k)
			}
		}
		for k := range p.opaque {
			mark(k)
		}
		for _, b := range p.out {
			for _, op := range b {
				if slices.Contains(creates, op.Kind) {
					mark(op.Path)
				}
			}
		}
		return kept
	}
	keptL := keptOn(p.l, DeleteLocal, Download, MkdirLocal, MoveLocal, ConflictLocal)
	keptR := keptOn(p.r, DeleteRemote, Upload, MkdirRemote, MoveRemote, ConflictRemote)

	replaced := map[string]bool{}
	for _, op := range p.out[bReplacedDir] {
		replaced[op.Path] = true
	}
	var dirDeletes []Op
	var kept []string
	for _, op := range p.out[bDirDelete] {
		if op.Kind == DeleteLocal && keptL[op.Path] || op.Kind == DeleteRemote && keptR[op.Path] {
			if replaced[op.Path] {
				kept = append(kept, op.Path)
			}
			continue
		}
		dirDeletes = append(dirDeletes, op)
	}
	p.out[bDirDelete] = dirDeletes
	p.out[bReplacedDir] = slices.DeleteFunc(p.out[bReplacedDir], func(op Op) bool { return slices.Contains(kept, op.Path) })
	for _, k := range kept {
		l, r := get(p.l, k), get(p.r, k)
		c := p.conflictName(k)
		if l.Kind == tree.File {
			p.add(bConflict, Op{Kind: ConflictLocal, From: k, Path: c, L: l})
			p.add(bTransfer, Op{Kind: Upload, Path: c, L: ptr(entryAt(*l, c))})
			p.add(bMkdir, Op{Kind: MkdirLocal, Path: k, R: r})
		} else {
			p.add(bConflict, Op{Kind: ConflictRemote, From: k, Path: c, R: r})
			p.add(bTransfer, Op{Kind: Download, Path: c, R: ptr(entryAt(*r, c))})
			p.add(bMkdir, Op{Kind: MkdirRemote, Path: k, L: l})
		}
	}
	for _, b := range []int{bConflict, bMkdir, bTransfer} {
		slices.SortStableFunc(p.out[b], func(x, y Op) int { return strings.Compare(x.Path, y.Path) })
	}
}

type move struct {
	local    bool
	from, to string
}

// moves pairs deletes with creates on the same side by inode and rewrites the
// model as if each move had run, so children compare under the new prefix.
// Nested moves are found on the next pass, against the rewritten model.
func (p *planner) moves() {
	for {
		batch := append(p.movesOn(true), p.movesOn(false)...)
		if len(batch) == 0 {
			return
		}
		for _, m := range batch {
			p.applyMove(m)
		}
	}
}

func (p *planner) movesOn(local bool) []move {
	here, there := p.l, p.r
	side := func(be BaseEntry) (tree.Entry, tree.Entry) { return be.L, be.R }
	if !local {
		here, there = p.r, p.l
		side = func(be BaseEntry) (tree.Entry, tree.Entry) { return be.R, be.L }
	}
	type cand struct {
		path string
		n    int
	}
	srcs := map[uint64]cand{}
	for k, be := range p.b {
		was, other := side(be)
		if was.Ino == 0 || p.opaque.Covers(k) {
			continue
		}
		if _, ok := here[k]; ok {
			continue
		}
		if t, ok := there[k]; !ok || !tree.Same(t, other) {
			continue
		}
		srcs[was.Ino] = cand{k, srcs[was.Ino].n + 1}
	}
	dsts := map[uint64]cand{}
	for k, e := range here {
		if _, ok := srcs[e.Ino]; !ok || e.Ino == 0 || p.opaque.Covers(k) {
			continue
		}
		_, inBase := p.b[k]
		_, onOther := there[k]
		if !inBase && !onOther {
			dsts[e.Ino] = cand{k, dsts[e.Ino].n + 1}
		}
	}
	var out []move
	for ino, d := range dsts {
		s := srcs[ino]
		was, _ := side(p.b[s.path])
		now := here[d.path]
		if s.n != 1 || d.n != 1 || was.Kind != now.Kind || now.Kind == tree.File && !tree.Same(was, now) {
			continue
		}
		out = append(out, move{local, s.path, d.path})
	}
	froms, tos := map[string]bool{}, map[string]bool{}
	for _, m := range out {
		froms[m.from], tos[m.to] = true, true
	}
	out = slices.DeleteFunc(out, func(m move) bool { return underAny(froms, m.from) || underAny(tos, m.to) })
	slices.SortFunc(out, func(a, b move) int { return strings.Compare(a.from, b.from) })
	return out
}

func underAny(set map[string]bool, k string) bool {
	for i := strings.LastIndexByte(k, '/'); i >= 0; i = strings.LastIndexByte(k, '/') {
		k = k[:i]
		if set[k] {
			return true
		}
	}
	return false
}

func (p *planner) applyMove(m move) {
	isDir := p.b[m.from].L.Kind == tree.Dir
	if m.local {
		r, l := p.r[m.from], p.l[m.to]
		p.add(bMove, Op{Kind: MoveRemote, From: m.from, Path: m.to, L: &l, R: &r})
		moveKeys(p.r, m.from, m.to, isDir, entryAt)
	} else {
		l, r := p.l[m.from], p.r[m.to]
		p.add(bMove, Op{Kind: MoveLocal, From: m.from, Path: m.to, L: &l, R: &r})
		moveKeys(p.l, m.from, m.to, isDir, entryAt)
	}
	moveKeys(p.b, m.from, m.to, isDir, baseAt)
	if isDir {
		for q := range p.opaque {
			if strings.HasPrefix(q, m.from+"/") {
				p.opaque[m.to+q[len(m.from):]] = true
			}
		}
	}
}
