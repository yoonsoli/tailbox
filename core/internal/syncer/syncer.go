package syncer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tailbox/internal/platform"
	"tailbox/internal/remote"
	"tailbox/internal/tree"
)

// ErrNeedsAttention is returned by Once while the drive waits on the user
// (Status().Attention says why). The cycle did everything else it could.
var ErrNeedsAttention = errors.New("drive needs attention")

var (
	attLocalChanged  = &Attention{Kind: "local_changed", Message: "로컬 폴더가 바뀌었습니다"}
	attRemoteChanged = &Attention{Kind: "remote_changed", Message: "서버 폴더가 바뀌었습니다"}
	attNotInit       = &Attention{Kind: "not_initialized", Message: "서버 폴더가 TailBox용으로 준비되어 있지 않습니다"}
)

type phase struct {
	state State
	msg   string
	att   *Attention
}

type evKind int

const (
	evPause evKind = iota
	evResume
	evConnecting
	evCycleStart
	evCycleEnd
)

type event struct {
	kind evKind
	msg  string
	att  *Attention
}

func (p phase) on(e event) phase {
	if e.kind == evPause {
		return phase{state: Paused, msg: "일시 중지됨"}
	}
	if p.state == Paused && e.kind != evResume {
		return p
	}
	switch e.kind {
	case evResume, evConnecting:
		return phase{state: Connecting, msg: "서버에 연결하는 중"}
	case evCycleStart:
		if p.state == NeedsAttention {
			return p
		}
		return phase{state: Syncing, msg: "동기화하는 중"}
	}
	switch {
	case e.att != nil:
		return phase{state: NeedsAttention, msg: e.att.Message, att: e.att}
	case e.msg != "":
		return phase{state: Error, msg: e.msg}
	}
	return phase{state: Idle, msg: "최신 상태"}
}

type failure struct {
	n     int
	err   string
	until time.Time
}

type deletion struct {
	at    time.Time
	side  string
	files int
	bytes int64
}

type conflictNote struct {
	path string
	at   time.Time
}

type Syncer struct {
	cfg   Config
	kickc chan struct{}

	settle       time.Duration
	beforeCommit func(key string)

	cycleMu sync.Mutex // one cycle at a time; guards the fields down to mu
	rem     remote.Remote
	fresh   bool
	loadErr error
	fold    *bool
	swept   bool
	settled time.Time
	tree    tree.Tree
	ropaque []string
	window  []deletion

	mu        sync.Mutex
	ph        phase
	paused    bool
	st        state
	dirty     bool
	savedAt   time.Time
	etag      string
	decision  *bool
	resetReq  bool
	cancel    context.CancelFunc
	failures  map[string]*failure
	transfers map[string]*Transfer
	conflicts []conflictNote
	lastSync  *time.Time
	queue     int
	files     int
	bytes     int64
	skipped   []string
	rate      Rate
	rateAt    time.Time
	rateUp    int64
	rateDown  int64

	saveMu        sync.Mutex
	upped, downed atomic.Int64
}

func newSyncer(cfg Config) *Syncer {
	s := &Syncer{
		cfg: cfg, kickc: make(chan struct{}, 1), settle: 2 * time.Second,
		failures: map[string]*failure{}, transfers: map[string]*Transfer{},
	}
	st, found, err := loadState(cfg.StatePath)
	// A base without ids is a new drive, or a reset that never reached the remote.
	s.st, s.fresh, s.loadErr = st, !found || st.LocalID == "" && st.RemoteID == "", err
	s.files, s.bytes = st.files()
	s.ph = phase{state: Connecting, msg: "서버에 연결하는 중"}
	if st.Held != nil {
		s.ph = s.ph.on(event{kind: evCycleEnd, att: holdAttention(st.Held)})
	}
	return s
}

func (s *Syncer) log(level, msg string) {
	if s.cfg.Log != nil {
		s.cfg.Log(level, msg)
	}
}

func (s *Syncer) emit(e event) {
	s.mu.Lock()
	s.ph = s.ph.on(e)
	s.mu.Unlock()
}

func (s *Syncer) kick() {
	select {
	case s.kickc <- struct{}{}:
	default:
	}
}

func (s *Syncer) setPaused(p bool) {
	s.mu.Lock()
	s.paused = p
	if p {
		s.ph = s.ph.on(event{kind: evPause})
		if s.cancel != nil {
			s.cancel()
		}
	} else {
		s.ph = s.ph.on(event{kind: evResume})
	}
	s.mu.Unlock()
	s.kick()
}

func (s *Syncer) confirmDeletes(accept bool) {
	s.mu.Lock()
	if s.st.Held != nil {
		s.decision = &accept
	}
	s.mu.Unlock()
	s.kick()
}

func (s *Syncer) reset() {
	s.mu.Lock()
	s.resetReq = true
	s.mu.Unlock()
	s.kick()
}

func (s *Syncer) trashDir() string { return filepath.Join(s.cfg.Local, ".tailbox", "trash") }

func (s *Syncer) once(ctx context.Context) error { return s.cycle(ctx) }

var reconnectDelays = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}

func (s *Syncer) run(ctx context.Context) {
	defer func() {
		s.cycleMu.Lock()
		if s.rem != nil {
			s.rem.Close()
			s.rem = nil
		}
		s.cycleMu.Unlock()
	}()
	rescan := time.NewTicker(cmp.Or(s.cfg.LocalRescan, 10*time.Second))
	defer rescan.Stop()
	var watching remote.Remote
	retry := 0
	var wake <-chan time.Time
	for {
		var delay <-chan time.Time
		s.mu.Lock()
		paused := s.paused
		s.mu.Unlock()
		if !paused {
			err := s.cycle(ctx)
			if ctx.Err() != nil {
				return
			}
			s.cycleMu.Lock()
			rem, settled := s.rem, s.settled
			s.cycleMu.Unlock()
			wake = nil
			if !settled.IsZero() {
				wake = time.After(time.Until(settled) + 200*time.Millisecond)
			}
			switch {
			case rem == nil:
				delay = time.After(reconnectDelays[min(retry, len(reconnectDelays)-1)])
				retry++
			case err == nil && s.dirtyAgain():
				retry = 0
				continue
			default:
				retry = 0
			}
			if rem != nil && rem != watching {
				watching = rem
				go s.watch(ctx, rem)
			}
		}
		if delay != nil {
			select {
			case <-ctx.Done():
				return
			case <-delay:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.kickc:
		case <-rescan.C:
		case <-wake:
		}
	}
}

func (s *Syncer) dirtyAgain() bool {
	select {
	case <-s.kickc:
		return true
	default:
		return false
	}
}

func (s *Syncer) watch(ctx context.Context, rem remote.Remote) {
	for ctx.Err() == nil {
		s.mu.Lock()
		etag := s.etag
		s.mu.Unlock()
		start := time.Now()
		changed, err := rem.Wait(ctx, etag)
		if err != nil {
			return
		}
		if changed {
			s.kick()
		}
		if changed || time.Since(start) < time.Second {
			select { // let the cycle pick up the new etag; never spin on a server that answers at once
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

func (s *Syncer) cycle(parent context.Context) error {
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cancel = nil
		s.queue = 0
		s.mu.Unlock()
	}()

	s.emit(event{kind: evCycleStart})
	att, opErr, err := s.sync(ctx)
	if errors.Is(err, remote.ErrDisconnected) && s.rem != nil {
		s.rem.Close()
		s.rem = nil
	}
	if serr := s.save(true); err == nil {
		err = serr
	}
	end := event{kind: evCycleEnd, att: att}
	if err != nil && parent.Err() == nil {
		end.msg = describe(err)
		s.log("error", end.msg)
	}
	s.emit(end)
	switch {
	case err != nil:
		return err
	case att != nil:
		return fmt.Errorf("%w: %s", ErrNeedsAttention, att.Message)
	}
	return opErr
}

func describe(err error) string {
	switch {
	case errors.Is(err, remote.ErrDisconnected):
		return "서버와 연결이 끊어졌습니다: " + err.Error()
	case errors.Is(err, fs.ErrNotExist):
		return "로컬 폴더를 찾을 수 없습니다: " + err.Error()
	}
	return err.Error()
}

func (s *Syncer) sync(ctx context.Context) (att *Attention, opErr, err error) {
	if s.loadErr != nil {
		return nil, nil, s.loadErr
	}
	if s.rem == nil {
		s.emit(event{kind: evConnecting})
		rem, err := s.cfg.Connect(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("서버에 연결할 수 없습니다: %w", err)
		}
		s.rem = rem
		s.emit(event{kind: evCycleStart})
	}
	root, err := os.OpenRoot(s.cfg.Local)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return nil, nil, err
	}
	rootIno := tree.FileID(rootInfo, s.cfg.Local)

	s.mu.Lock()
	if s.resetReq {
		s.resetReq = false
		s.st = state{Base: Base{Entries: map[string]BaseEntry{}}}
		s.dirty, s.fresh = true, true
		s.failures = map[string]*failure{}
		s.window = nil
		s.decision = nil
	}
	s.mu.Unlock()

	if att, err := s.identify(ctx, root, rootIno); att != nil || err != nil {
		return att, nil, err
	}
	x := &executor{s: s, ctx: ctx, rem: s.rem, root: root}
	if s.fold == nil {
		fold := caseInsensitive(root)
		s.fold = &fold
	}
	x.fold = *s.fold
	now := time.Now()
	if !s.swept {
		s.swept = true
		x.sweepParts(now)
	}

	snap, err := tree.Scan(s.cfg.Local)
	if err != nil {
		return nil, nil, err
	}
	if snap.RootIno != rootIno {
		return nil, nil, errors.New("로컬 폴더가 동기화 중에 다른 폴더로 바뀌었습니다")
	}
	x.disk = snap.Disk
	rtree, err := s.remoteTree(ctx)
	if errors.Is(err, remote.ErrNotInitialized) {
		return attNotInit, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	opaque := s.opaqueSet(snap, rtree, now)
	allowed := s.applyDecision()
	same := map[string]bool{}
	for _, k := range HashCandidates(snap.Entries, rtree, s.st.Base, opaque) {
		lh, lerr := x.hashLocal(k)
		rh, rerr := s.rem.Hash(ctx, k)
		if errors.Is(rerr, remote.ErrDisconnected) || ctx.Err() != nil {
			return nil, nil, cmpErr(ctx.Err(), rerr)
		}
		if lerr != nil || rerr != nil {
			opaque[k] = true
			continue
		}
		same[k] = lh == rh
	}

	ops := Plan(snap.Entries, rtree, s.st.Base, opaque, PlanOpts{Host: s.cfg.Hostname, Now: now, SameContent: same})
	ops, hold, executed := s.guard(ops, allowed, now)
	s.mu.Lock()
	if !holdsEqual(s.st.Held, hold) {
		s.st.Held, s.dirty = hold, true
	}
	s.queue = len(ops)
	s.mu.Unlock()

	done, failed, fatal := x.run(ops)
	if done > 0 {
		s.kick()
	}
	s.recordDeletes(executed, now)
	s.pruneFailures(ops, now)
	if fatal != nil {
		return nil, nil, fatal
	}
	s.mu.Lock()
	t := time.Now()
	s.lastSync = &t
	s.mu.Unlock()
	if len(failed) > 0 {
		opErr = fmt.Errorf("%d개 항목을 동기화하지 못했습니다: %w", len(failed), errors.Join(failed[:min(len(failed), 5)]...))
	}
	if hold != nil {
		return holdAttention(hold), opErr, nil
	}
	return nil, opErr, nil
}

// identify compares both roots with the ids recorded when the drive was made.
// Only a new drive calls Init, so a remote that lost its id is never re-created by accident.
func (s *Syncer) identify(ctx context.Context, root *os.Root, rootIno uint64) (*Attention, error) {
	var info remote.Info
	var err error
	if s.fresh {
		if err := ensureLocalID(root); err != nil {
			return nil, err
		}
		platform.HideFolder(filepath.Join(s.cfg.Local, ".tailbox"))
		info, err = s.rem.Init(ctx)
	} else {
		info, err = s.rem.Ping(ctx)
	}
	if errors.Is(err, remote.ErrNotInitialized) {
		return attNotInit, nil
	}
	if err != nil {
		return nil, err
	}
	id, _ := root.ReadFile(".tailbox/id")
	localID := ""
	if v := strings.TrimSpace(string(id)); v != "" {
		localID = fmt.Sprintf("%s:%d", v, rootIno)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fresh {
		s.st.LocalID, s.st.RemoteID = localID, info.RootID
		s.fresh, s.dirty = false, true
		return nil, nil
	}
	switch {
	case localID != s.st.LocalID:
		return attLocalChanged, nil
	case info.RootID != s.st.RemoteID:
		return attRemoteChanged, nil
	}
	return nil, nil
}

func ensureLocalID(root *os.Root) error {
	if err := root.MkdirAll(".tailbox", 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(".tailbox/id", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(randHex(16) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func caseInsensitive(root *os.Root) bool {
	if root.MkdirAll(".tailbox", 0o755) != nil || root.WriteFile(".tailbox/CaseProbe", nil, 0o644) != nil {
		return false
	}
	defer root.Remove(".tailbox/CaseProbe")
	_, err := root.Lstat(".tailbox/caseprobe")
	return err == nil
}

// remoteTree fetches the remote listing (304 reuses the last one). Entries
// with paths this side cannot represent or store (12:30.log on Windows)
// become opaque, never absent.
func (s *Syncer) remoteTree(ctx context.Context) (tree.Tree, error) {
	s.mu.Lock()
	etag := s.etag
	s.mu.Unlock()
	if s.tree == nil {
		etag = ""
	}
	res, err := s.rem.Tree(ctx, etag)
	if err != nil {
		return nil, err
	}
	if res.NotModified {
		return s.tree, nil
	}
	t := make(tree.Tree, len(res.Entries))
	opaque := slices.Clone(res.Opaque)
	for _, e := range res.Entries {
		if p, err := tree.Clean(e.Path); err != nil || p != e.Path || p == "" || e.Kind != tree.File && e.Kind != tree.Dir || !tree.Storable(p) {
			opaque = append(opaque, e.Path)
			continue
		}
		t[e.Path] = e
	}
	s.tree, s.ropaque = t, opaque
	s.mu.Lock()
	s.etag = res.ETag
	s.mu.Unlock()
	return t, nil
}

func (s *Syncer) opaqueSet(snap *tree.Snapshot, rtree tree.Tree, now time.Time) OpaqueSet {
	o := OpaqueSet{}
	var shown []string
	for _, p := range slices.Concat(snap.Opaque, s.ropaque) {
		o[p] = true
		shown = append(shown, p)
	}
	if *s.fold {
		for _, p := range tree.FoldCollisions(rtree) {
			o[p] = true
			shown = append(shown, p)
		}
	}
	s.settled = time.Time{}
	for k, e := range snap.Entries {
		mt := time.Unix(0, e.Mtime)
		if d := now.Sub(mt); e.Kind == tree.File && d < s.settle && d > -s.settle {
			o[k] = true
			if until := mt.Add(s.settle); until.After(s.settled) {
				s.settled = until
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.failures {
		if f.until.After(now) {
			o[k] = true
		}
	}
	slices.Sort(shown)
	shown = slices.Compact(shown)
	s.skipped = shown[:min(len(shown), 20)]
	return o
}

func (s *Syncer) applyDecision() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, held := s.decision, s.st.Held
	s.decision = nil
	if d == nil || held == nil {
		return nil
	}
	if *d {
		allowed := map[string]bool{}
		for _, p := range held.Paths {
			allowed[p] = true
		}
		return allowed
	}
	for _, p := range held.Paths {
		delete(s.st.Entries, p)
	}
	s.st.Held, s.dirty = nil, true
	return nil
}

func deleteSide(k OpKind) string {
	switch k {
	case DeleteLocal:
		return "local"
	case DeleteRemote:
		return "remote"
	}
	return ""
}

// guard holds back one side's deletes when, with the last 10 minutes' deletes,
// they would exceed 50 files and 30% of the files in the base, 1,000 files, or 1 GiB.
// Deletes the user already accepted pass. It returns the ops to run, the hold,
// and the guarded deletes it let through (for the window).
func (s *Syncer) guard(ops []Op, allowed map[string]bool, now time.Time) ([]Op, *Hold, []Op) {
	if s.cfg.AutoConfirmDeletes {
		return ops, nil, nil
	}
	baseFiles, _ := s.st.files()
	s.window = slices.DeleteFunc(s.window, func(d deletion) bool { return now.Sub(d.at) > 10*time.Minute })
	var held *Hold
	trip := map[string]bool{}
	for _, side := range []string{"local", "remote"} {
		files, bytes := 0, int64(0)
		for _, d := range s.window {
			if d.side == side {
				files, bytes = files+d.files, bytes+d.bytes
			}
		}
		h := &Hold{Side: side}
		for _, op := range ops {
			if deleteSide(op.Kind) != side || allowed[op.Path] {
				continue
			}
			h.Paths = append(h.Paths, op.Path)
			if e := cmp.Or(op.L, op.R); e.Kind == tree.File {
				h.Files++
				files++
				bytes += e.Size
			}
		}
		if h.Files > 0 && (files > 50 && files*10 > baseFiles*3 || files > 1000 || bytes > 1<<30) {
			trip[side] = true
			if held == nil || s.st.Held != nil && s.st.Held.Side == side {
				held = h
			}
		}
	}
	var run, executed []Op
	for _, op := range ops {
		side := deleteSide(op.Kind)
		switch {
		case side == "" || allowed[op.Path]:
			run = append(run, op)
		case !trip[side]:
			run = append(run, op)
			executed = append(executed, op)
		}
	}
	return run, held, executed
}

func holdsEqual(a, b *Hold) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Side == b.Side && slices.Equal(a.Paths, b.Paths)
}

func holdAttention(h *Hold) *Attention {
	where := "서버에서"
	if h.Side == "local" {
		where = platform.ThisComputer + "에서"
	}
	return &Attention{Kind: "deletes", Message: fmt.Sprintf("파일 %d개를 %s 지우려고 합니다. 확인해 주세요", h.Files, where)}
}

func (s *Syncer) recordDeletes(executed []Op, now time.Time) {
	for _, op := range executed {
		e := cmp.Or(op.L, op.R)
		if e.Kind != tree.File {
			continue
		}
		s.mu.Lock()
		_, still := s.st.Entries[op.Path]
		s.mu.Unlock()
		if !still {
			s.window = append(s.window, deletion{at: now, side: deleteSide(op.Kind), files: 1, bytes: e.Size})
		}
	}
}

func (s *Syncer) pruneFailures(ops []Op, now time.Time) {
	touched := map[string]bool{}
	for _, op := range ops {
		touched[op.Path], touched[op.From] = true, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.failures {
		if !touched[k] && !f.until.After(now) {
			delete(s.failures, k)
		}
	}
}

func (s *Syncer) setBase(k string, l, r *tree.Entry) {
	s.mu.Lock()
	if l == nil && r == nil {
		delete(s.st.Entries, k)
	} else {
		s.st.Entries[k] = BaseEntry{L: entryAt(*l, k), R: entryAt(*r, k)}
	}
	s.dirty = true
	s.mu.Unlock()
	s.save(false)
}

func (s *Syncer) moveBase(from, to string, dir bool, l, r *tree.Entry) {
	s.mu.Lock()
	moveKeys(s.st.Entries, from, to, dir, baseAt)
	s.mu.Unlock()
	s.setBase(to, l, r)
}

func (s *Syncer) noteConflict(p string) {
	s.log("warn", "충돌 사본을 만들었습니다: "+p)
	s.mu.Lock()
	s.conflicts = append(s.conflicts, conflictNote{p, time.Now()})
	s.mu.Unlock()
}

// finished books one op's outcome. A path that fails 3 times in a row backs
// off for 1 minute, doubling up to an hour, and is opaque meanwhile.
func (s *Syncer) finished(op Op, err error) {
	if err == nil {
		s.log("info", op.String())
	} else {
		s.log("warn", fmt.Sprintf("%s: %v", op, err))
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue--
	for _, k := range []string{op.Path, op.From} {
		if k == "" {
			continue
		}
		if err == nil {
			delete(s.failures, k)
			continue
		}
		f := s.failures[k]
		if f == nil {
			f = &failure{}
			s.failures[k] = f
		}
		f.n++
		f.err = err.Error()
		if f.n >= 3 {
			f.until = now.Add(min(time.Minute<<min(f.n-3, 6), time.Hour))
		}
	}
}

func (s *Syncer) startTransfer(p, dir string, total int64) func(int64) {
	t := &Transfer{Path: p, Dir: dir, Total: total}
	s.mu.Lock()
	s.transfers[p] = t
	s.mu.Unlock()
	counter := &s.upped
	if dir == "down" {
		counter = &s.downed
	}
	return func(n int64) {
		counter.Add(n)
		s.mu.Lock()
		t.Done += n
		s.mu.Unlock()
	}
}

func (s *Syncer) endTransfer(p string) {
	s.mu.Lock()
	delete(s.transfers, p)
	s.mu.Unlock()
}

func (s *Syncer) save(force bool) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	if !s.dirty || !force && time.Since(s.savedAt) < 30*time.Second {
		s.mu.Unlock()
		return nil
	}
	data, err := json.Marshal(&s.st)
	s.dirty, s.savedAt = false, time.Now()
	s.files, s.bytes = s.st.files()
	s.mu.Unlock()
	if err == nil {
		err = writeAtomic(s.cfg.StatePath, data)
	}
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		return fmt.Errorf("동기화 상태를 저장하지 못했습니다: %w", err)
	}
	return nil
}

func (s *Syncer) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if dt := now.Sub(s.rateAt).Seconds(); dt >= 0.5 {
		up, down := s.upped.Load(), s.downed.Load()
		if !s.rateAt.IsZero() {
			s.rate.Up = 0.5*s.rate.Up + 0.5*float64(up-s.rateUp)/dt
			s.rate.Down = 0.5*s.rate.Down + 0.5*float64(down-s.rateDown)/dt
		}
		s.rateAt, s.rateUp, s.rateDown = now, up, down
	}
	st := Status{
		State: s.ph.state, Message: s.ph.msg, Attention: s.ph.att, LastSync: s.lastSync,
		Files: s.files, Bytes: s.bytes, Queue: max(s.queue, 0), Rate: s.rate,
		Transfers: []Transfer{}, Conflicts: []string{}, Failures: []Failure{}, Skipped: slices.Clone(s.skipped),
	}
	if st.Skipped == nil {
		st.Skipped = []string{}
	}
	if st.State == Syncing && st.Queue > 0 {
		st.Message = fmt.Sprintf("%d개 항목을 동기화하는 중", st.Queue)
	}
	for _, t := range s.transfers {
		st.Transfers = append(st.Transfers, *t)
	}
	slices.SortFunc(st.Transfers, func(a, b Transfer) int { return strings.Compare(a.Path, b.Path) })
	if h := s.st.Held; h != nil {
		st.PendingDeletes = &PendingDeletes{Side: h.Side, Count: h.Files}
	}
	s.conflicts = slices.DeleteFunc(s.conflicts, func(c conflictNote) bool { return now.Sub(c.at) > 24*time.Hour })
	for _, c := range s.conflicts {
		st.Conflicts = append(st.Conflicts, c.path)
	}
	for k, f := range s.failures {
		if f.n >= 3 {
			st.Failures = append(st.Failures, Failure{Path: k, Error: f.err, RetryAt: f.until})
		}
	}
	slices.SortFunc(st.Failures, func(a, b Failure) int { return strings.Compare(a.Path, b.Path) })
	return st
}
