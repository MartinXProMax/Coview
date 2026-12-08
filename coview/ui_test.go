package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"coview/voice"
)

func TestVersionLess(t *testing.T) {
	for _, c := range []struct {
		a, b string
		less bool
	}{{"0.2.2", "0.2.3", true}, {"0.2.3", "0.2.3", false}, {"0.2.10", "0.2.9", false}, {"0.2", "0.2.1", true}, {"1.0.0", "0.9.9", false},
		{"", "0.2.3", true}, {"0.2.3", "", false}, {"", "", false}} {
		if versionLess(c.a, c.b) != c.less {
			t.Errorf("versionLess(%q, %q) = %v", c.a, c.b, !c.less)
		}
	}
	if n := newestIn(&RoomState{Members: []Member{{Version: "0.2.3"}, {}, {Version: "0.2.10"}}}); n != "0.2.10" {
		t.Errorf("newestIn = %q", n)
	}
}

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

	expect("lobby", "和朋友一起看", "创建房间", "加入房间", "房间口令", "个人资料", "别人看到的你")
	tt.Click("更换头像")
	expect("avatar-menu", "选择图片…", "恢复默认头像")
	tt.Click("更换头像")
	tt.Focus("简介")
	tt.Type("周五固定放电影")
	expect("profile-typing", "7/40")
	tt.Advance(time.Second) // saved once the typing stops

	// A picture picked opens to crop: its left half red, its right half blue. Zoomed in and
	// dragged right as far as it goes, the circle shows only red.
	pic := filepath.Join(dir, "pick.png")
	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	for y := range 400 {
		for x := range 600 {
			c := color.RGBA{220, uint8(40 + y/4), 60, 255}
			if x >= 300 {
				c = color.RGBA{40, uint8(80 + y/4), 220, 255}
			}
			img.Set(x, y, c)
		}
	}
	f, _ := os.Create(pic)
	png.Encode(f, img)
	f.Close()
	u.openPicture(pic)
	expect("crop", "调整头像", "拖动图片选择要显示的部分，滚轮或滑块缩放。", "换一张", "使用这张头像")
	stage, ok := tt.Find("头像取景，可拖动，方向键移动，加减号缩放")
	if !ok {
		t.Fatal("crop: no stage")
	}
	// At first the circle shows the middle: the picture, wider than the square, overflows it on
	// both sides alike.
	shown, _ := tt.Find("要裁剪的图片")
	if l, r := stage.X-shown.X, shown.X+shown.W-stage.X-stage.W; l < 10 || math.Abs(float64(l-r)) > 1 {
		t.Errorf("crop: the picture at %+v overflows the square at %+v by %v left and %v right", shown, stage, l, r)
	}
	mid := ui.Point{X: stage.X + stage.W/2, Y: stage.Y + stage.H/2}
	tt.Wheel(mid, 0, -200, false, 0)
	tt.Drag(mid, ui.Point{X: mid.X + 300, Y: mid.Y})
	expect("crop-moved", "使用这张头像")
	tt.Click("使用这张头像")
	for i := 0; u.myPic.Peek() == ""; i++ { // made off the main thread
		if i == 100 {
			t.Fatal("crop: no avatar made")
		}
		time.Sleep(20 * time.Millisecond)
		tt.Advance(50 * time.Millisecond)
	}
	if tt.HasText("调整头像") {
		t.Error("crop: still open once the avatar was made")
	}
	out, err := jpeg.Decode(bytes.NewReader(ctrl.OwnAvatar()))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, b, _ := out.At(150, 80).RGBA(); r < b {
		t.Errorf("crop: the avatar's right edge is r%d b%d, want the picture's red left", r>>8, b>>8)
	}
	expect("lobby-avatar", "个人资料")
	tt.Resize(1000, 760)
	expect("lobby-bar", "个人资料", "更换头像", "简介")
	if tt.HasText("别人看到的你") {
		t.Error("lobby-bar: the preview shows beside a bar")
	}
	tt.Resize(1280, 800)
	for i := 0; readPrefs(dir).Bio != "周五固定放电影"; i++ { // saved off the main thread
		if i == 100 {
			t.Errorf("bio typed not saved: %+v", readPrefs(dir))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	tt.Click("设置")
	expect("settings", "外观", "跟随系统", "均衡", "垂直同步", "检查更新", "源代码", "以 GPL-3.0 发布")
	if voice.Available() {
		expect("settings-voice", "语音", "麦克风", "扬声器", "说话方式", "自动检测", "降噪")
		if tt.HasText("说话键") {
			t.Error("settings-voice: a talk key with speech detection")
		}
		u.talkMode.Set(1)
		expect("settings-ptt", "说话键", "鼠标后退键")
		for i := 0; readPrefs(dir).Voice != (VoicePrefs{PushToTalk: true}); i++ {
			if i == 100 {
				t.Errorf("push-to-talk not saved: %+v", readPrefs(dir).Voice)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		u.talkMode.Set(0)
	}
	tt.Click("关闭设置")

	// the owner, with friends in the room and nobody sharing yet
	ctrl.mu.Lock()
	ctrl.room = NewRoom("周五电影夜", true)
	ctrl.token, ctrl.roomURL, ctrl.lastOK = "t", "http://127.0.0.1:1", time.Now()
	ctrl.state = &RoomState{Name: "周五电影夜", AllowAll: true, AllowInvite: true, You: "a", Members: []Member{
		{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明"}, {ID: "c", Name: "阿花"}}}
	ctrl.mu.Unlock()
	u.refresh() // now, not at the next poll: the Tester's clock is not the poller's
	expect("room-owner", "周五电影夜", "邀请朋友", "允许所有成员共享", "允许成员邀请朋友", "开始共享", "小明", "阿花", "关闭房间", "聊天", "还没有人说话", "房主的 CoView 版本较旧，暂时不能聊天。")
	// closing the window asks in CoView's own look, not Windows' message box
	closed := false
	u.askClose(closeAsk{"关闭 CoView 会解散房间", "你是房主。关闭后房间就没有了，房间里的人会马上回到首页。", "解散房间并关闭"}, func() { closed = true })
	expect("close-ask", "关闭 CoView 会解散房间", "解散房间并关闭", "取消")
	tt.Click("取消")
	settle()
	if closed || u.closeOn.Peek() {
		t.Errorf("close-ask: cancel closed %v, still open %v", closed, u.closeOn.Peek())
	}
	u.askClose(closeAsk{"关闭 CoView 会解散房间", "", "解散房间并关闭"}, func() { closed = true })
	settle()
	tt.Click("解散房间并关闭")
	settle()
	if !closed {
		t.Error("close-ask: the button did not close")
	}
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

	// a member, while the owner shares, with some chat
	at := time.Date(2026, 12, 5, 21, 3, 0, 0, time.Local).UnixMilli()
	minute := int64(time.Minute / time.Millisecond)
	ctrl.mu.Lock()
	ctrl.room = nil
	ctrl.state = &RoomState{Name: "周五电影夜", AllowAll: true, You: "b", Share: &Share{Seq: 1, MemberID: "a", Title: "Elden Ring", Ready: true},
		Members:  []Member{{ID: "a", Name: "Heaney", Owner: true, Version: "0.2.3"}, {ID: "b", Name: "小明"}, {ID: "c", Name: "阿花", Bio: "只看不玩的云玩家"}},
		Features: []string{featureChat}, AllowInvite: true, Invite: &Invite{Passcode: "482913", Addrs: []string{"192.168.1.20"}}}
	ctrl.chat = []ChatMessage{
		{Seq: 1, Time: at, Text: "小明 加入了房间"},
		{Seq: 2, From: "a", Name: "Heaney", Time: at + minute, Text: "今晚打大树守卫，谁来出主意"},
		{Seq: 3, From: "a", Name: "Heaney", Time: at + minute, Text: "画面卡不卡？"},
		{Seq: 4, From: "b", Name: "小明", Time: at + 2*minute, Text: "很流畅，60 帧"},
		{Seq: 5, Time: at + 3*minute, Text: "Heaney 开始共享「Elden Ring」"},
		{Seq: 6, From: "c", Name: "阿花", Time: at + 4*minute, Text: "左边那条路可以绕过去，先别硬打，等它挥完斧子再上，这一段我看攻略说要卡视角"},
	}
	ctrl.mu.Unlock()
	u.refresh() // now, not at the next poll: the Tester's clock is not the poller's
	// the owner runs a newer CoView than this test build, which has no version
	expect("room-member", "Heaney", "离开房间", "邀请朋友", "房间里有人用的是 CoView 0.2.3，你的是 开发版。大家版本一致时最稳，建议更新。", "更新 CoView", "旧版本",
		"只看不玩的云玩家", "聊天", "今晚打大树守卫，谁来出主意", "画面卡不卡？", "很流畅，60 帧", "小明 加入了房间 · 21:03", "Heaney 开始共享「Elden Ring」 · 21:06")
	tt.Click("邀请朋友")
	expect("room-member-invite", "复制邀请（地址和口令）", "482913"[:1], "房主允许大家邀请，复制后发给朋友就行。")
	if tt.HasText("允许成员邀请朋友") {
		t.Error("room-member-invite: the owner's switches show to a member")
	}
	tt.Click("邀请朋友")
	settle()
	if n := u.unread(); n != 0 {
		t.Errorf("room-member: %d unread with the chat in view", n)
	}
	tt.Focus("聊天输入框")
	tt.Type("我也来")
	expect("chat-typing", "发送")
	if u.draft.Peek() != "我也来" {
		t.Errorf("chat-typing: the line holds %q", u.draft.Peek())
	}
	// 专注观看 hides the chat: what comes meanwhile counts as unread, until the chat shows again
	u.focus.Set(true)
	v := u.v.Peek()
	v.Chat = append(slices.Clone(v.Chat), ChatMessage{Seq: 7, From: "c", Name: "阿花", Time: at + 5*minute, Text: "冲"},
		ChatMessage{Seq: 8, From: "b", Name: "小明", Time: at + 5*minute, Text: "好"})
	u.v.Set(v)
	settle()
	if n := u.unread(); n != 1 {
		t.Errorf("focused: %d unread, want 1 (阿花's; 小明's is your own)", n)
	}
	u.focus.Set(false)
	settle()
	if n := u.unread(); n != 0 {
		t.Errorf("back from focus: %d unread", n)
	}

	// the owner's CoView has voice: 阿花 and Heaney are in it, 阿花 muted
	if tt.HasText("加入语音") {
		t.Error("room-member: a join button while the owner has no voice")
	}
	ctrl.mu.Lock()
	st := *ctrl.state
	st.Features = []string{featureChat, featureVoice}
	st.Members = slices.Clone(st.Members)
	st.Members[0].Voice, st.Members[0].Slot = true, 0
	st.Members[2].Voice, st.Members[2].Slot, st.Members[2].Muted = true, 1, true
	ctrl.state = &st
	ctrl.mu.Unlock()
	u.refresh()
	if voice.Available() {
		expect("voice-join", "加入语音")
	}
	v = u.v.Peek()
	v.Voice = VoiceView{Can: true, On: true, Connected: true}
	u.v.Set(v)
	u.speaking.Set([]string{"a", "b"})
	if voice.Available() { // the bar shows only where CoView has voice
		expect("voice-on", "语音已连接", "说话时大家都能听到")
	}
	v.Voice.Muted = true
	u.v.Set(v)
	u.speaking.Set([]string{"a"})
	if voice.Available() {
		expect("voice-muted", "麦克风已关闭")
	}

	tt.Resize(560, 760)
	expect("room-narrow", "周五电影夜")
	tt.Resize(1280, 800)

	// a toast in the room sits above the chat's line to write in
	u.errMsg.Set("语音连不上房主")
	expect("toast-room", "语音连不上房主")
	u.errMsg.Set("")

	// kicked while in the voice, with the chat full and a member's volume open: back to the
	// lobby, which says why
	u.speaking.Set([]string{"a"})
	if b, ok := tt.Find("调节 Heaney 的音量"); ok {
		tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
	}
	settle()
	ctrl.mu.Lock()
	ctrl.leave("你被房主移出了房间")
	ctrl.mu.Unlock()
	u.refresh()
	expect("kicked", "你被房主移出了房间", "创建房间")
	if r, ok := tt.Find("提示"); !ok || r.X < 0 || r.X+r.W > 1280 {
		t.Errorf("kicked: the notice at %+v, off the window", r)
	}
}
