package main

import (
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestParseInvite(t *testing.T) {
	v := View{Room: &RoomState{Name: "周五电影夜"}, LocalIPs: []string{"192.168.1.20", "100.64.0.3"}, Passcode: "042917"}
	addr, code, ok := parseInvite(inviteText(v))
	if !ok || addr != "192.168.1.20 / 100.64.0.3" || code != "042917" {
		t.Fatalf("parseInvite(invite) = %q, %q, %v", addr, code, ok)
	}
	for _, s := range []string{"192.168.1.20", "地址：192.168.1.20", "地址：1.2.3.4\n口令：12ab56"} {
		if _, _, ok := parseInvite(s); ok {
			t.Errorf("parseInvite(%q) read it as an invite", s)
		}
	}
}

// TestScenes walks the window through the lobby, a room and the settings, light and dark, and checks
// each shows what it should. COVIEW_SHOTS=<folder> also saves a picture of each, to look at.
func TestScenes(t *testing.T) {
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewController(dir, id)
	u := &coviewUI{ctrl: ctrl}
	tt := ui.NewTester(u.view, 1280, 800)
	settle := func() { tt.Advance(time.Second) }
	expect := func(scene string, texts ...string) {
		t.Helper()
		settle()
		for _, s := range texts {
			if !tt.HasText(s) {
				t.Errorf("%s: no %q in %q", scene, s, tt.Texts())
			}
		}
		shots := os.Getenv("COVIEW_SHOTS")
		if shots == "" {
			return
		}
		for _, dark := range []bool{false, true} {
			tt.SetDark(dark)
			settle()
			name := scene + "-light.png"
			if dark {
				name = scene + "-dark.png"
			}
			f, err := os.Create(filepath.Join(shots, name))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		tt.SetDark(false)
	}

	expect("lobby", "和朋友一起看", "创建房间", "加入房间", "房间口令")
	tt.Click("设置")
	expect("settings", "外观", "跟随系统", "均衡", "垂直同步", "检查更新")
	tt.Click("关闭设置")

	// the owner, with friends in the room and nobody sharing yet
	ctrl.mu.Lock()
	ctrl.room = NewRoom("周五电影夜", true)
	ctrl.token, ctrl.roomURL, ctrl.lastOK = "t", "http://127.0.0.1:1", time.Now()
	ctrl.state = &RoomState{Name: "周五电影夜", AllowAll: true, You: "a", Members: []Member{
		{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明"}, {ID: "c", Name: "阿花"}}}
	ctrl.mu.Unlock()
	u.refresh() // now, not at the next poll: the Tester's clock is not the poller's
	expect("room-owner", "周五电影夜", "邀请朋友", "开始共享", "小明", "阿花", "关闭房间")
	u.openPicker(false)
	expect("picker", "选择要共享的窗口", "刷新列表")
	tt.Click("取消")
	u.kick.Set(Member{ID: "b", Name: "小明"})
	expect("kick", "把 小明 移出房间？")
	tt.Click("取消")
	u.update.Set(&mygo.Update{Version: "0.2.1", Notes: "- 直播红点会闪了\n- 修好了窄窗口下的设置"})
	u.updateOn.Set(true)
	expect("update", "有新版本", "CoView 0.2.1 可以更新了", "直播红点会闪了", "离开房间并更新")
	u.installFailed(fmt.Errorf("mygo: installing the update: %w", &os.LinkError{Op: "rename", Old: "CoView.exe", New: ".CoView.exe.old-1", Err: fs.ErrPermission}))
	expect("update-denied", "Windows 不让 CoView 替换", "下载安装包")
	tt.Click("以后再说")

	// a member, while the owner shares
	ctrl.mu.Lock()
	ctrl.room = nil
	ctrl.state = &RoomState{Name: "周五电影夜", AllowAll: true, You: "b", Share: &Share{Seq: 1, MemberID: "a", Title: "Elden Ring", Ready: true},
		Members: []Member{{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明"}}}
	ctrl.mu.Unlock()
	u.refresh() // now, not at the next poll: the Tester's clock is not the poller's
	expect("room-member", "Heaney", "离开房间")

	tt.Resize(560, 760)
	expect("room-narrow", "周五电影夜")
}
