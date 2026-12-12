package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"time"

	"tailbox/internal/platform"
	"tailbox/internal/remote"
	"tailbox/internal/tailscale"
)

type SpeedResult struct {
	RTTms    float64 `json:"rttMs"`
	DownMBps float64 `json:"downMBps"` // 10^6 bytes per second
	UpMBps   float64 `json:"upMBps"`
	Path     string  `json:"path"` // "direct" | "relay"
	ViaIP    string  `json:"viaIP"`
	Verdict  string  `json:"verdict"`
	Kind     string  `json:"-"`
}

type speedClient interface {
	SpeedDown(ctx context.Context, n int64) (time.Duration, error)
	SpeedUp(ctx context.Context, n int64) (time.Duration, error)
}

// Speedtest measures RTT (median of 10 pings), n incompressible bytes each way,
// and whether Tailscale reaches the peer directly or through a DERP relay.
func Speedtest(ctx context.Context, r remote.Remote, sp remote.Spec, n int64) (*SpeedResult, error) {
	sc, ok := r.(speedClient)
	if !ok {
		return nil, errors.New("this remote cannot run a speed test")
	}
	var rtts []float64
	for i := 0; i < 10; i++ {
		start := time.Now()
		if _, err := r.Ping(ctx); err != nil && !errors.Is(err, remote.ErrNotInitialized) {
			return nil, err
		}
		rtts = append(rtts, float64(time.Since(start).Microseconds())/1000)
	}
	sort.Float64s(rtts)
	res := &SpeedResult{RTTms: rtts[len(rtts)/2], Path: "direct", Kind: sp.Kind}
	down, err := sc.SpeedDown(ctx, n)
	if err != nil {
		return nil, err
	}
	up, err := sc.SpeedUp(ctx, n)
	if err != nil {
		return nil, err
	}
	res.DownMBps = float64(n) / down.Seconds() / 1e6
	res.UpMBps = float64(n) / up.Seconds() / 1e6
	if ip := tailnetIP(ctx, sp); ip != "" {
		res.ViaIP = ip
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if p, err := tailscale.Ping(pctx, ip); err == nil && !p.Direct {
			res.Path = "relay"
		}
		cancel()
	}
	res.Verdict = Verdict(*res)
	return res, nil
}

func tailnetIP(ctx context.Context, sp remote.Spec) string {
	host := ""
	switch sp.Kind {
	case "ssh":
		host, _, _ = remote.ResolveSSH(ctx, sp)
	case "tailscale":
		if u, err := url.Parse(sp.URL); err == nil {
			host = u.Hostname()
		}
	}
	if tailscale.IsTailnetIP(host) {
		return host
	}
	addrs, _ := net.DefaultResolver.LookupHost(ctx, host)
	for _, a := range addrs {
		if tailscale.IsTailnetIP(a) {
			return a
		}
	}
	return ""
}

// Verdict explains in plain Korean what limits the measured speed. Rules are
// checked in order; the first that fits names the limiter.
func Verdict(r SpeedResult) string {
	other := "서버"
	if r.Kind == "tailscale" {
		other = "상대 컴퓨터"
	}
	best := max(r.DownMBps, r.UpMBps)
	mbps := best * 8
	gib := func(mbs float64) string {
		s := int(1073.741824 / mbs)
		if s < 90 {
			return fmt.Sprintf("1GB 파일은 약 %d초", s)
		}
		return fmt.Sprintf("1GB 파일은 약 %d분 %d초", s/60, s%60)
	}
	switch {
	case r.Path == "relay":
		return fmt.Sprintf("Tailscale이 직접 연결하지 못하고 릴레이(DERP) 서버를 거치고 있어서 초당 %.1fMB에 그쳐요. 두 기기가 UDP로 직접 연결되면(공유기·방화벽 설정) 훨씬 빨라질 수 있어요.", best)
	case mbps >= 75 && mbps <= 105:
		return fmt.Sprintf("%s 회선이 약 100Mbps라서 초당 약 %.0fMB가 한계예요(%s). 이 이상은 소프트웨어로 빨라지지 않고, 회선이나 스위치 포트를 1Gbps로 바꿔야 해요. 텍스트·코드처럼 압축되는 파일은 이보다 빠르게 옮겨져요.", other, best, gib(best))
	case r.UpMBps > 0 && r.DownMBps > 2.5*r.UpMBps:
		return fmt.Sprintf("받기(초당 %.1fMB)보다 올리기(초당 %.1fMB)가 훨씬 느려요. %s 쪽 업로드 회선이 한계예요.", r.DownMBps, r.UpMBps, platform.ThisComputer)
	case r.DownMBps > 0 && r.UpMBps > 2.5*r.DownMBps:
		return fmt.Sprintf("올리기(초당 %.1fMB)보다 받기(초당 %.1fMB)가 훨씬 느려요. %s 쪽 업로드 회선이 한계예요.", r.UpMBps, r.DownMBps, other)
	case r.RTTms > 80:
		return fmt.Sprintf("왕복 지연이 %.0fms로 길어요. 큰 파일은 초당 %.1fMB로 괜찮지만, 작은 파일이 많으면 느리게 느껴질 수 있어요.", r.RTTms, best)
	case mbps >= 400:
		return fmt.Sprintf("초당 %.0fMB로 1Gbps급 속도가 나와요(%s). 이 정도면 디스크 속도가 한계일 수 있어요.", best, gib(best))
	case mbps < 75:
		return fmt.Sprintf("초당 %.1fMB예요(%s). 와이파이라면 공유기 가까이 가거나 유선으로 연결하면 빨라질 수 있어요.", best, gib(best))
	}
	return fmt.Sprintf("초당 %.1fMB예요(%s).", best, gib(best))
}
