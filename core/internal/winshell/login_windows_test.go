package winshell

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestRunAtLoginToggles(t *testing.T) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	old, _, oldErr := k.GetStringValue(runValue)
	defer func() {
		if oldErr == nil {
			k.SetStringValue(runValue, old)
		} else {
			k.DeleteValue(runValue)
		}
	}()
	for _, on := range []bool{true, true, false, false, true, false} {
		if err := setRunAtLogin(on); err != nil {
			t.Fatalf("setRunAtLogin(%v): %v", on, err)
		}
		v, _, err := k.GetStringValue(runValue)
		if stored := err == nil && v == launchCommand(); runAtLogin() != on || stored != on {
			t.Fatalf("after setRunAtLogin(%v): runAtLogin() = %v, Run value %q (%v)", on, runAtLogin(), v, err)
		}
	}
}
