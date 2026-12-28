package winshell

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/vj1024/ssh-tunnel/engine"
)

// rows lists the labels of the entries a menu shows as clickable rows:
// separators have none, submenus stand for themselves.
func rows(items []trayEntry) []string {
	var out []string
	for _, it := range items {
		if !it.sep {
			out = append(out, it.label)
		}
	}
	return out
}

func find(items []trayEntry, label string) trayEntry {
	for _, it := range items {
		if it.label == label {
			return it
		}
	}
	return trayEntry{}
}

// The last two rows are 重启 and 退出 whatever else is configured, and there
// is a menu at all even with nothing configured.
func TestTrayMenuAlwaysOffersRestartAndQuit(t *testing.T) {
	wayOut := []string{"重启", "退出"}
	var many []engine.Tunnel
	for i := range 40 {
		many = append(many, engine.Tunnel{ID: strconv.Itoa(i), Name: "t" + strconv.Itoa(i), Enabled: i%2 == 0})
	}
	cases := map[string]struct {
		cfg  engine.Config
		want []string
	}{
		"nothing configured": {
			want: []string{"显示主窗口", "重启", "退出"},
		},
		"one server, many tunnels": {
			cfg:  engine.Config{Servers: []engine.Server{{ID: "a", Name: "remote", Tunnels: many}}},
			want: []string{"显示主窗口", "remote（未启用）", "全部停止", "重启", "退出"},
		},
	}
	for name, c := range cases {
		got := rows(trayMenu(c.cfg, engine.State{}))
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
		if n := len(got); n < 2 || !reflect.DeepEqual(got[n-2:], wayOut) {
			t.Errorf("%s: the menu does not end with %q: %q", name, wayOut, got)
		}
	}
}

// Each server is one submenu holding its tunnels; the title tells the
// server's state, as the menu is all the user sees when the window is hidden.
func TestTrayMenuPutsTheTunnelsInSubmenus(t *testing.T) {
	cfg := engine.Config{Servers: []engine.Server{
		{ID: "a", Name: "remote", Tunnels: []engine.Tunnel{
			{ID: "t1", Name: "orca", Enabled: true},
			{ID: "t2", Name: "", Enabled: false},
		}},
		{ID: "b", Name: ""},
	}}
	st := engine.State{Servers: []engine.ServerStatus{
		{ID: "a", State: engine.StateConnected},
		{ID: "b", State: engine.StateReconnecting},
	}}
	items := trayMenu(cfg, st)

	remote := find(items, "remote（在线）")
	if remote.entries == nil || len(remote.entries) != 2 {
		t.Fatalf("remote's submenu: %+v", remote)
	}
	if orca := remote.entries[0]; orca.label != "orca" || !orca.checked || orca.action != trayToggle || orca.tunnelID != "t1" {
		t.Errorf("orca: %+v", orca)
	}
	if second := remote.entries[1]; second.checked || second.action != trayToggle || second.tunnelID != "t2" {
		t.Errorf("the disabled tunnel: %+v", second)
	}

	unnamed := find(items, "未命名服务器（重连中）")
	if len(unnamed.entries) != 1 || !unnamed.entries[0].disabled || unnamed.entries[0].action != trayNone {
		t.Errorf("a server without tunnels: %+v", unnamed)
	}
}

// The helper gets the old process and the arguments the program was started
// with; starting again hands exactly those on.
func TestRestartKeepsTheArguments(t *testing.T) {
	args := []string{"--hidden", "-data", "D:\\tunnels"}
	helper := restartArgs(4242, args)
	want := []string{"--restart-wait", "4242", "--hidden", "-data", "D:\\tunnels"}
	if !reflect.DeepEqual(helper, want) {
		t.Fatalf("helper command line: got %q, want %q", helper, want)
	}
	if got := AfterRestartFlag(helper); !reflect.DeepEqual(got, args) {
		t.Errorf("started again with %q, want %q", got, args)
	}
	if got := AfterRestartFlag([]string{"-restart-wait", "7"}); len(got) != 0 {
		t.Errorf("a helper without further arguments starts %q", got)
	}
}
