// Package winshell is the Windows app around the engine: a notification-area
// icon with a menu, and the console in a Microsoft Edge app window. It mirrors
// the Mac shell in macos/Sources.
package winshell

// status is the part of the engine's GET /api/status the tray reads.
type status struct {
	Drives []driveStatus `json:"drives"`
}

type driveStatus struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Local string `json:"local"`
	State string `json:"state"`
}

// Overall is the one state the tray icon shows for all drives.
type Overall int

const (
	Idle Overall = iota
	Syncing
	Attention
)

// overall reads the status the way the Mac menu bar does: no answer, or any
// drive in error or waiting on the user (or in a state this shell does not
// know), is Attention; else any drive syncing or connecting is Syncing.
func overall(st *status) Overall {
	if st == nil {
		return Attention
	}
	o := Idle
	for _, d := range st.Drives {
		switch d.State {
		case "idle", "paused":
		case "syncing", "connecting":
			o = Syncing
		default:
			return Attention
		}
	}
	return o
}

func allPaused(st *status) bool {
	if st == nil || len(st.Drives) == 0 {
		return false
	}
	for _, d := range st.Drives {
		if d.State != "paused" {
			return false
		}
	}
	return true
}

// summary is the menu's status line and the icon's tooltip. The tray exists
// only once the engine is up, so no status means the engine did not answer.
func summary(st *status) string {
	if st == nil {
		return "엔진 응답 없음"
	}
	switch overall(st) {
	case Syncing:
		return "동기화 중…"
	case Attention:
		return "확인이 필요합니다"
	}
	switch {
	case len(st.Drives) == 0:
		return "드라이브 없음"
	case allPaused(st):
		return "일시정지됨"
	}
	return "모두 최신 상태"
}
