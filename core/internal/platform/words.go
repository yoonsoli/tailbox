// Package platform holds what differs between the operating systems TailBox
// runs on and is used by more than one package.
package platform

import "runtime"

// ThisComputer is how messages name the computer TailBox runs on, and Tray is
// where Tailscale's icon sits on it, in the words the console uses.
var ThisComputer, Tray = func() (string, string) {
	switch runtime.GOOS {
	case "darwin":
		return "이 Mac", "메뉴 막대"
	case "windows":
		return "이 PC", "알림 영역"
	}
	return "이 컴퓨터", "알림 영역"
}()
