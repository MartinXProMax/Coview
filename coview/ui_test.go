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
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
	// the settings window: the directory of categories, the chosen one's parts under it
	expect("settings", "设置目录", "通用", "画面", "声音", "弹幕", "画笔", "外观", "跟随系统", "检查更新", "源代码", "以 GPL-3.0 发布")
	for _, part := range []string{"外观", "更新", "关于"} {
		if _, ok := tt.Find(part); !ok {
			t.Errorf("settings: no %q in the directory", part)
		}
	}
	if tt.HasText("垂直同步") || tt.HasText("显示弹幕") {
		t.Error("settings: another category's settings on 通用")
	}
	tt.Click("画面")
	expect("settings-picture", "画质", "编码与解码", "显示", "独立窗口", "均衡", "分辨率", "垂直同步", "不在最前面时静音")
	if tt.HasText("检查更新") {
		t.Error("settings-picture: 通用 still shows")
	}
	tt.Click("显示") // the directory's second level scrolls the page to its part
	settle()
	if r, ok := tt.Find("垂直同步"); !ok || r.Y > 400 {
		t.Errorf("settings-picture: 显示 chosen, yet 垂直同步 is at %v", r)
	}
	tt.Click("声音")
	expect("settings-sound", "音量", "共享内容")
	if voice.Available() {
		expect("settings-voice", "语音", "麦克风", "扬声器", "说话方式", "自动检测", "降噪", "播放别人的音效")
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
	tt.Click("弹幕")
	expect("settings-danmaku", "显示", "样式", "显示弹幕", "聊天同时发成弹幕", "字号", "速度", "显示区域", "不透明度")
	tt.Click("画笔")
	expect("settings-pen", "共享时", "笔", "怎么画", "颜色", "粗细", "形状", "笔迹停留", "一直保留")
	u.ov.dmSize.Set(2)
	u.ov.danmakuSend.Set(false)
	for i := 0; readPrefs(dir).Danmaku.Size != 3 || !readPrefs(dir).Danmaku.Private; i++ { // saved off the main thread
		if i == 100 {
			t.Errorf("bullet comment settings not saved: %+v", readPrefs(dir).Danmaku)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	u.ov.danmakuSend.Set(true)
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
	// The window's own poll puts the controller's state back and, outside a picture, ends focus
	// mode; should it come meanwhile, try again.
	for i := 0; ; i++ {
		u.focus.Set(true)
		v := u.v.Peek()
		v.Chat = append(slices.Clone(v.Chat), ChatMessage{Seq: 7, From: "c", Name: "阿花", Time: at + 5*minute, Text: "冲"},
			ChatMessage{Seq: 8, From: "b", Name: "小明", Time: at + 5*minute, Text: "好"})
		u.v.Set(v)
		settle()
		if u.focus.Peek() || i == 10 {
			break
		}
	}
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
	st.Features = []string{featureChat, featureVoice, featureMusic}
	st.Members = slices.Clone(st.Members)
	st.Members[0].Voice, st.Members[0].Slot = true, 0
	st.Members[2].Voice, st.Members[2].Slot, st.Members[2].Muted = true, 1, true
	ctrl.state = &st
	ctrl.mu.Unlock()
	u.refresh()
	if voice.Available() {
		expect("voice-join", "加入语音")
	}
	v := u.v.Peek()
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

	// background music: 阿花 plays a song; then we play one, and open the mixer and the library
	ctrl.mu.Lock()
	ctrl.lastOK = time.Now() // the room is not there: not long enough to give up on it
	ctrl.mu.Unlock()
	if voice.Available() { // the card shows only where CoView has sound
		// where Windows can record one program (10 2004 or later), the card offers the music apps too
		pickSong := "选一首歌放给大家听"
		if appAudioSupported() {
			pickSong = "选一首歌，或者放音乐软件的声音"
		}
		expect("music-none", "声音", "背景音乐", pickSong)
		ctrl.mu.Lock()
		st := *ctrl.state
		st.Music = &Music{DJ: st.Members[2].ID, Title: "晴天", Seq: 1}
		ctrl.state = &st
		ctrl.mu.Unlock()
		u.refresh()
		expect("music-theirs", "晴天", st.Members[2].Name+" 在放")
		// ours: a player 63 s into a song of 223, that nothing reads from
		done := make(chan struct{})
		close(done)
		ctrl.mu.Lock()
		st = *ctrl.state
		st.Music = &Music{DJ: st.You, Title: "稻香", Seq: 2}
		ctrl.state = &st
		ctrl.music = &musicPlayer{songs: []Song{{Title: "稻香"}}, cur: songMark{song: 0, offset: 63, frames: 223 * voice.Rate},
			wake: make(chan struct{}, 1), finished: done}
		ctrl.musicTitle = "稻香"
		ctrl.mu.Unlock()
		u.refresh()
		expect("music-mine", "稻香", "你在放 · 1:03 / 3:43")
		for _, b := range []string{"上一首", "暂停", "下一首", "停止播放"} {
			if _, ok := tt.Find(b); !ok {
				t.Errorf("music-mine: no %q button", b)
			}
		}
	}
	if voice.Available() { // the mixer's button shows only where CoView has sound
		tt.Click("声音控制台：分别调节共享内容、背景音乐和语音的音量")
		expect("mixer", "声音控制台", "共享内容", "语音", "有人说话时压低")
	}
	u.lvMusic.Set(50)
	u.duck.Set(false)
	for i := 0; !reflect.DeepEqual(readPrefs(dir).Sound, SoundPrefs{Music: 50, NoDuck: true}); i++ { // saved off the main thread
		if i == 100 {
			t.Errorf("mixer levels not saved: %+v", readPrefs(dir).Sound)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	u.mixOpen.Set(false)
	lib := filepath.Join(dir, "歌")
	writeTone(t, filepath.Join(lib, "稻香.mp3.wav"), 8000, 1, 440, 0.1)
	writeTone(t, filepath.Join(lib, "晴天.wav"), 8000, 1, 440, 0.1)
	if err := ctrl.SetMusicLibrary(lib); err != nil {
		t.Fatal(err)
	}
	u.refresh()
	u.library.Set(true)
	expect("library", "音乐库", lib, "稻香.mp3", "晴天", "换文件夹…", "随机")
	u.songQuery.Set("晴")
	settle()
	if tt.HasText("稻香.mp3") {
		t.Error("library: a song the search leaves out still shows")
	}
	// a program's sound, where Windows can record one: the programs making sound, then ours playing
	var apps fakeApps
	apps.install(t)
	u.refresh()
	if voice.Available() {
		settle()
		if err := tt.Click("音乐软件"); err != nil {
			t.Error(err)
		}
		for end := time.Now().Add(3 * time.Second); len(u.apps.Peek()) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			settle() // the list comes from a goroutine of its own
		}
		expect("library-apps", "音乐库", "本地音乐", "网易云音乐", "稻香 - 周杰伦", "微信", "现在没有声音", "它的声音会原样放给大家听，别的声音不会。切歌、暂停在那个软件里操作。")
		if u.appPick.Peek() != "42" {
			t.Errorf("library-apps: %q chosen, want the program playing", u.appPick.Peek())
		}
	}
	u.library.Set(false)
	ctrl.mu.Lock()
	st = *ctrl.state
	st.Music = nil
	ctrl.state = &st
	ctrl.endMusic()
	ctrl.mu.Unlock()
	u.refresh()
	if voice.Available() {
		ctrl.mu.Lock()
		ctrl.lastOK = time.Now()
		st = *ctrl.state
		st.Music = &Music{DJ: st.You, Title: "稻香 - 周杰伦", Seq: 3}
		ctrl.state = &st
		ctrl.app = &appCapture{pid: 42, name: "网易云音乐", closed: make(chan struct{})}
		ctrl.musicTitle, ctrl.musicSeq, ctrl.musicSince = "稻香 - 周杰伦", 3, time.Now()
		ctrl.mu.Unlock()
		u.refresh()
		expect("music-app", "稻香 - 周杰伦", "你在放「网易云音乐」的声音")
		if _, ok := tt.Find("停止播放"); !ok {
			t.Error("music-app: no 停止播放 button")
		}
		for _, b := range []string{"上一首", "暂停", "下一首"} {
			if _, ok := tt.Find(b); ok {
				t.Errorf("music-app: a %q button for a program's sound", b)
			}
		}
		ctrl.mu.Lock()
		st = *ctrl.state
		st.Music = nil
		ctrl.state = &st
		ctrl.endMusic()
		ctrl.mu.Unlock()
		u.refresh()
	}

	// the effects board: the board's own sounds, then editing it; a member's effects muted
	ctrl.mu.Lock()
	ctrl.lastOK = time.Now()
	st = *ctrl.state
	st.Features = append(slices.Clone(st.Features), featureSfx)
	ctrl.state = &st
	ctrl.sfxLast, ctrl.sfxLastAt = SfxPlay{From: st.Members[2].ID, Name: "掌声"}, time.Now()
	ctrl.mu.Unlock()
	u.refresh()
	if voice.Available() {
		tt.Resize(1280, 1300) // the members too, under the sound
		expect("sfx", "音效板", "Boom", "钢管", "Whoop", "喇叭", "Womp", "Ba dum tss", "掌声", "叮", "错误", st.Members[2].Name+"：掌声", "大家都听得到。Ctrl+Alt+1~9 按前 9 个，在游戏里也能按。")
		if _, ok := tt.Find("屏蔽 " + st.Members[2].Name + " 的音效"); !ok {
			t.Error("sfx: no way to mute a member's effects")
		}
		if err := tt.Click("屏蔽 " + st.Members[2].Name + " 的音效"); err != nil {
			t.Error(err)
		}
		settle()
		if !ctrl.SfxMuted(st.Members[2].ID) {
			t.Error("sfx: muting a member's effects did not reach the controller")
		}
		if err := tt.Click("编辑音效板"); err != nil {
			t.Error(err)
		}
		expect("sfx-edit", "添加", "恢复默认音效", "Ctrl+Alt+1~9 快捷键")
		if err := tt.Click("删除 叮"); err != nil {
			t.Error(err)
		}
		for i := 0; len(ctrl.Pads()) != len(builtinSounds)-1; i++ {
			if i == 100 {
				t.Fatalf("sfx-edit: a sound deleted stays: %+v", ctrl.Pads())
			}
			time.Sleep(20 * time.Millisecond)
		}
		u.refresh()
		settle()
		if tt.HasText("叮") {
			t.Error("sfx-edit: the sound deleted still shows")
		}
		if err := tt.Click("恢复默认音效"); err != nil {
			t.Error(err)
		}
		for i := 0; len(ctrl.Pads()) != len(builtinSounds); i++ {
			if i == 100 {
				t.Fatalf("sfx-edit: reset did not bring the board's sounds back: %+v", ctrl.Pads())
			}
			time.Sleep(20 * time.Millisecond)
		}
		tt.Click("完成")
		tt.Click("声音控制台：分别调节共享内容、背景音乐和语音的音量")
		expect("mixer-sfx", "音效", "播放别人的音效")
		u.mixOpen.Set(false)
		tt.Resize(1280, 800)
	}

	tt.Resize(560, 760)
	expect("room-narrow", "周五电影夜")
	// the settings in a narrow window: the directory keeps the categories alone
	tt.Click("设置")
	expect("settings-narrow", "设置目录", "通用", "画笔")
	tt.Click("关闭设置")
	settle()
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

func TestFitVideo(t *testing.T) {
	for _, c := range []struct {
		w, h float32
		want ui.Rect
	}{
		{1600, 900, ui.Rect{X: 0, Y: 0, W: 1600, H: 900}},
		{1000, 900, ui.Rect{X: 0, Y: 168.75, W: 1000, H: 562.5}}, // narrower: bars above and below
		{2000, 900, ui.Rect{X: 200, Y: 0, W: 1600, H: 900}},      // wider: bars at the sides
		{0, 900, ui.Rect{}},
	} {
		if got := fitVideo(c.w, c.h); got != c.want {
			t.Errorf("fitVideo(%v, %v) = %+v, want %+v", c.w, c.h, got, c.want)
		}
	}
}

// TestOverlayBullets: bullet comments cross the picture from its right edge, each on a line of its
// own while there are free ones, the user's own boxed; the rest wait their turn, and none come
// while the user turned them off. COVIEW_SHOTS=<folder> saves a picture of them.
func TestOverlayBullets(t *testing.T) {
	st := newOverlayState(Prefs{})
	o := newOverlay(st, nil, nil)
	tt := ui.NewTester(o.view, 640, 400) // wider than the picture is tall: bars above and below
	tt.Advance(100 * time.Millisecond)
	if want := (ui.Rect{X: 0, Y: 20, W: 640, H: 360}); o.video != want {
		t.Fatalf("picture at %+v, want %+v", o.video, want)
	}
	o.post(overlayNews{you: "b", bullets: []ChatMessage{{From: "a", Danmaku: true, Text: "前方高能"}, {From: "b", Danmaku: true, Text: "我也来\n凑热闹"},
		{From: "c", Danmaku: true, Text: strings.Repeat("长", 80)}}})
	tt.Advance(1500 * time.Millisecond)
	if len(o.flying) != 3 {
		t.Fatalf("%d flying, %d waiting, want 3 flying", len(o.flying), len(o.waiting))
	}
	for i, b := range o.flying {
		if b.lane != i || b.own != (i == 1) {
			t.Errorf("bullet %d: lane %d, own %v", i, b.lane, b.own)
		}
	}
	if o.flying[1].text != "我也来 凑热闹" || utf8.RuneCountInString(o.flying[2].text) != bulletRunes {
		t.Errorf("texts %q, %q", o.flying[1].text, o.flying[2].text)
	}
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / 640
	white := 0
	for y := int(20 * scale); y < int(100*scale); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			if c := img.RGBAAt(x, y); c.A > 200 && c.R > 220 && c.G > 220 && c.B > 220 {
				white++
			}
		}
	}
	if white < 100 {
		t.Errorf("%d white pixels where the bullet comments fly", white)
	}
	if a := img.RGBAAt(int(4*scale), int(4*scale)).A; a != 0 {
		t.Errorf("the bar above the picture has alpha %d with the pen off, want clear", a)
	}
	if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
		f, err := os.Create(filepath.Join(shots, "overlay-danmaku.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
	tt.Advance(25 * time.Second) // the long one crosses slowest: the picture's width and its own
	if len(o.flying)+len(o.waiting) != 0 {
		t.Errorf("%d still flying after they crossed", len(o.flying)+len(o.waiting))
	}

	// more than the top half has lines for: the rest wait, and go once there is room
	var many []ChatMessage
	for i := range 10 {
		many = append(many, ChatMessage{From: "a", Danmaku: true, Text: "第" + itoa(i) + "条"})
	}
	o.post(overlayNews{bullets: many})
	tt.Advance(100 * time.Millisecond)
	if len(o.flying) != 7 || len(o.waiting) != 3 {
		t.Errorf("%d flying, %d waiting, want 7 and 3", len(o.flying), len(o.waiting))
	}
	tt.Advance(3 * time.Second)
	if len(o.waiting) != 0 {
		t.Errorf("%d still waiting for a line", len(o.waiting))
	}
	st.danmakuOn.Set(false)
	tt.Advance(100 * time.Millisecond)
	o.post(overlayNews{bullets: many})
	tt.Advance(100 * time.Millisecond)
	if len(o.flying)+len(o.waiting) != 0 {
		t.Errorf("turned off, yet %d flying", len(o.flying)+len(o.waiting))
	}
}

// TestOverlayPen: with the pen on, the mouse draws strokes that go to the room as they grow, in
// the color and shape picked on the toolbar; the others' show with their drawer's name while drawn;
// the user's own fade when their time is up, or go with the eraser. COVIEW_SHOTS=<folder> saves a
// picture of it.
func TestOverlayPen(t *testing.T) {
	var sent []InkStroke
	cleared := 0
	st := newOverlayState(Prefs{Pen: PenPrefs{Color: 2}}) // yellow
	o := newOverlay(st, func(s InkStroke) { sent = append(sent, s) }, func() { cleared++ })
	tt := ui.NewTester(o.view, 640, 400)
	tt.Advance(100 * time.Millisecond)
	tt.Drag(ui.Point{X: 100, Y: 100}, ui.Point{X: 300, Y: 150})
	if len(o.ink)+len(sent) != 0 {
		t.Fatalf("drew with the pen off: %+v", sent)
	}
	st.penOn.Set(true)
	tt.Advance(500 * time.Millisecond)
	for _, name := range []string{"画笔工具", "黄色", "粗", "箭头", "清除我画的", "退出画笔"} {
		if _, ok := tt.Find(name); !ok {
			t.Errorf("no %q on the toolbar", name)
		}
	}
	tt.Drag(ui.Point{X: 100, Y: 100}, ui.Point{X: 300, Y: 150})
	tt.Advance(100 * time.Millisecond)
	if len(sent) < 2 {
		t.Fatalf("sent %d updates of the stroke", len(sent))
	}
	if s := sent[len(sent)-1]; s.ID != "1" || !s.Done || s.Color != "#ffd60a" || s.Shape != "free" || len(s.Pts) < 2 || s.Life != 5000 {
		t.Errorf("sent %+v", s)
	}
	tt.Click("箭头")
	tt.Advance(100 * time.Millisecond)
	if st.penShape.Peek() != 2 {
		t.Fatalf("shape %d after clicking the arrow", st.penShape.Peek())
	}
	tt.Drag(ui.Point{X: 120, Y: 260}, ui.Point{X: 360, Y: 200})
	tt.Advance(100 * time.Millisecond)
	if s := sent[len(sent)-1]; s.ID != "2" || s.Shape != "arrow" || len(s.Pts) != 2 || !s.Done {
		t.Errorf("sent %+v", s)
	}
	// 阿花 draws a box, and is still drawing
	o.post(overlayNews{you: "b", ink: &inkAnswer{Seq: 3, Strokes: []InkStroke{{ID: "c-1", From: "c", Name: "阿花", Color: "#0a84ff",
		Width: .015, Shape: "rect", Pts: [][2]float32{{.6, .1}, {.9, .4}}}, {ID: "b-9", From: "b", Pts: [][2]float32{{0, 0}}}}}})
	tt.Advance(100 * time.Millisecond)
	if len(o.ink) != 3 || len(o.theirs) != 1 {
		t.Fatalf("%d strokes, %d theirs, want 3 and 1 (ours come back from the room, and are skipped)", len(o.ink), len(o.theirs))
	}
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / 640
	at := func(x, y float32) color.RGBA { return img.RGBAAt(int(x*scale), int(y*scale)) }
	if c := at(480, 56); c.B < 200 || c.R > 80 {
		t.Errorf("the top of 阿花's box is %+v, want blue", c)
	}
	if c := at(200, 125); c.R < 200 || c.G < 160 || c.B > 100 {
		t.Errorf("the middle of the line drawn is %+v, want yellow", c)
	}
	if a := at(4, 4).A; a == 0 || a > 6 {
		t.Errorf("the bar above the picture has alpha %d with the pen on, want a faint veil (1 to 6)", a)
	}
	if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
		f, err := os.Create(filepath.Join(shots, "overlay-pen.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
	tt.Advance(6 * time.Second) // ours stay 5 seconds; 阿花's is still drawn
	if len(o.ink) != 1 || o.ink[0].ID != "c-1" {
		t.Errorf("after 6 s: %d strokes", len(o.ink))
	}
	tt.Drag(ui.Point{X: 100, Y: 100}, ui.Point{X: 200, Y: 100})
	tt.Click("清除我画的")
	tt.Advance(100 * time.Millisecond)
	if cleared != 1 || len(o.ink) != 1 {
		t.Errorf("eraser: cleared %d times, %d strokes left", cleared, len(o.ink))
	}
	o.post(overlayNews{reset: true}) // a new picture
	tt.Advance(100 * time.Millisecond)
	if len(o.ink) != 0 {
		t.Errorf("%d strokes on a new picture", len(o.ink))
	}
	tt.Click("退出画笔")
	tt.Advance(100 * time.Millisecond)
	if st.penOn.Peek() {
		t.Error("the pen is still on")
	}
}

// TestTipLane: Moonlight's window, over the stage, would hide whatever the page draws there, the
// top of a tooltip of the controls under the picture among it. So the picture stops short of the
// stage's bottom by as much as such a tip reaches over the stage, in the page and in focus mode.
func TestTipLane(t *testing.T) {
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewController(dir, id)
	u := &coviewUI{ctrl: ctrl}
	tt := ui.NewTester(u.view, 1280, 800)
	viewer := &proc{done: make(chan struct{})} // a Moonlight that is watching, its window found
	viewer.marked.Store(true)
	viewer.window.Store(1)
	ctrl.mu.Lock()
	ctrl.token, ctrl.roomURL, ctrl.lastOK = "t", "http://127.0.0.1:1", time.Now()
	ctrl.state = &RoomState{Name: "周五电影夜", You: "b", Share: &Share{Seq: 1, MemberID: "a", Title: "Elden Ring", Ready: true},
		Members: []Member{{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明"}}, Features: []string{featureChat, featureDanmaku, featureInk}}
	ctrl.viewer = viewer
	ctrl.mu.Unlock()
	defer func() { ctrl.mu.Lock(); ctrl.viewer = nil; ctrl.mu.Unlock() }()
	u.refresh()
	tt.Advance(time.Second)

	// the bullet comments' switch and the pen's, by the mouse and the keyboard
	for _, name := range []string{"弹幕", "画笔"} {
		if _, ok := tt.Find(name); !ok {
			t.Errorf("no %s button under the picture", name)
		}
	}
	tt.Click("画笔")
	tt.Advance(100 * time.Millisecond)
	if !u.ov.penOn.Peek() {
		t.Error("the pen button did not turn the pen on")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Key(0, ui.KeyD)
	tt.Advance(100 * time.Millisecond)
	if u.ov.penOn.Peek() || u.ov.danmakuOn.Peek() {
		t.Errorf("Esc and D: pen %v, bullet comments %v", u.ov.penOn.Peek(), u.ov.danmakuOn.Peek())
	}
	tt.Key(0, ui.KeyP)
	tt.Advance(100 * time.Millisecond)
	if !u.ov.penOn.Peek() {
		t.Error("P did not turn the pen on")
	}
	if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
		f, err := os.Create(filepath.Join(shots, "controls-pen.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	// once the picture closes, so does the pen
	ctrl.mu.Lock()
	ctrl.viewer = nil
	ctrl.mu.Unlock()
	u.refresh()
	tt.Advance(time.Second)
	if u.ov.penOn.Peek() {
		t.Error("the pen stayed on without a picture")
	}
	ctrl.mu.Lock()
	ctrl.viewer = viewer
	ctrl.mu.Unlock()
	u.refresh()
	tt.Advance(time.Second)

	for _, focus := range []bool{true, false} { // focus first: in the test the stage reports once it changes
		u.focus.Set(focus)
		tt.Advance(time.Second)
		if err := tt.Hover("弹出为独立窗口"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(2 * time.Second)
		var tip *ui.Rect
		for _, n := range tt.Access().Nodes {
			if n.Role == ui.RoleTooltip {
				tip = &ui.Rect{X: float32(n.Bounds.X), Y: float32(n.Bounds.Y), W: float32(n.Bounds.W), H: float32(n.Bounds.H)}
			}
		}
		if tip == nil {
			t.Fatalf("focus %v: no tooltip shows", focus)
		}
		ctrl.mu.Lock()
		picture := ctrl.stage
		ctrl.mu.Unlock()
		stage := u.stage.LayoutBounds()
		if picture[3] <= 0 || picture[3] >= stage.H {
			t.Errorf("focus %v: the picture is %v high in a stage %v high, want a little less", focus, picture[3], stage.H)
		}
		if bottom := picture[1] + picture[3]; bottom > tip.Y {
			t.Errorf("focus %v: the picture reaches down to %v, over the tooltip, which starts at %v", focus, bottom, tip.Y)
		}
		if lane := stage.H - picture[3]; lane > tipRoom {
			t.Errorf("focus %v: the picture leaves %v free, more than a tip needs (%v)", focus, lane, tipRoom)
		}
		tt.MoveTo(ui.Point{X: 5, Y: 400})
		tt.Advance(time.Second)
	}
}

// TestCoverVideo: a point drawn on the picture lands on the same spot of the shared window on the
// sharer's screen, whatever the window's shape: Sunshine fits the window into the 16:9 picture, as
// large as fits and centered (display_vram.cpp), and coverVideo undoes that.
func TestCoverVideo(t *testing.T) {
	for _, win := range [][2]float32{{1600, 900}, {800, 1000}, {2000, 600}, {1280, 1024}} {
		w, h := win[0], win[1]
		k := min(1920/w, 1080/h) // Sunshine's picture is 1920×1080
		ox, oy := (1920-w*k)/2, (1080-h*k)/2
		v := coverVideo(w, h)
		for _, pt := range [][2]float32{{0, 0}, {w / 2, h / 2}, {w, h}, {w * .3, h * .8}} {
			u := [2]float32{(ox + pt[0]*k) / 1920, (oy + pt[1]*k) / 1080} // where a viewer draws it
			got := [2]float32{v.X + u[0]*v.W, v.Y + u[1]*v.H}
			if math.Abs(float64(got[0]-pt[0])) > .05 || math.Abs(float64(got[1]-pt[1])) > .05 {
				t.Errorf("%v×%v window: drawn at %v of the picture, lands at %v, want %v", w, h, u, got, pt)
			}
		}
	}
}

// TestOverlayShare: over the shared window, bullet comments cross all of it, not a 16:9 part of it;
// the sharer draws in the picture's terms; and the settings hide either there. COVIEW_SHOTS=<folder>
// saves a picture of it.
func TestOverlayShare(t *testing.T) {
	var sent []InkStroke
	st := newOverlayState(Prefs{})
	o := newOverlay(st, func(s InkStroke) { sent = append(sent, s) }, nil)
	tt := ui.NewTester(o.view, 640, 640) // a square window
	tt.Advance(100 * time.Millisecond)
	if !o.showOn.Load() {
		t.Error("the overlay would not show over the shared window by default")
	}
	o.onShare.Store(true)
	o.post(overlayNews{mode: true})
	tt.Advance(100 * time.Millisecond)
	if want := coverVideo(640, 640); o.video != want {
		t.Fatalf("picture at %+v, want %+v", o.video, want)
	}
	o.post(overlayNews{you: "a", bullets: []ChatMessage{{From: "b", Danmaku: true, Text: "这把稳了"}}})
	o.post(overlayNews{you: "a", ink: &inkAnswer{Seq: 1, Strokes: []InkStroke{{ID: "c-1", From: "c", Name: "阿花", Color: "#0a84ff",
		Width: .015, Shape: "ellipse", Pts: [][2]float32{{.4, .3}, {.6, .7}}}}}})
	tt.Advance(1500 * time.Millisecond)
	if len(o.flying) != 1 {
		t.Fatalf("%d flying", len(o.flying))
	}
	img := tt.Image()
	scale := float32(img.Bounds().Dx()) / 640
	white := 0
	for y := 0; y < int(40*scale); y++ { // the window's top, where a 16:9 picture inside it would have a bar
		for x := 0; x < img.Bounds().Dx(); x++ {
			if c := img.RGBAAt(x, y); c.A > 200 && c.R > 220 && c.G > 220 && c.B > 220 {
				white++
			}
		}
	}
	if white < 50 {
		t.Errorf("%d white pixels at the window's top, where the bullet comment flies", white)
	}
	// 阿花's ellipse spans .4 to .6 of the picture's width, which reaches past the square window
	if c := img.RGBAAt(int(320*scale), int(192*scale)); c.B < 200 {
		t.Errorf("the top of 阿花's ellipse is %+v, want blue", c)
	}
	if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
		f, err := os.Create(filepath.Join(shots, "overlay-share.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}

	st.penOn.Set(true)
	tt.Advance(500 * time.Millisecond)
	if r, ok := tt.Find("画笔工具"); ok {
		t.Errorf("the pen's tools at %+v over the shared window, while the sharer's toolbar has them", r)
	}
	st.barOn.Set(false) // 显示共享工具栏 off: the overlay has them again
	tt.Advance(500 * time.Millisecond)
	if r, ok := tt.Find("画笔工具"); !ok || r.Y+r.H < 600 {
		t.Errorf("the toolbar at %+v, want at the window's bottom", r)
	}
	tt.Drag(ui.Point{X: 320, Y: 320}, ui.Point{X: 420, Y: 320})
	tt.Advance(100 * time.Millisecond)
	if len(sent) == 0 {
		t.Fatal("drew nothing")
	}
	if p := sent[len(sent)-1].Pts[0]; math.Abs(float64(p[0]-.5)) > .01 || math.Abs(float64(p[1]-.5)) > .01 {
		t.Errorf("the window's middle went to the room as %v of the picture, want its middle", p)
	}
	st.penOn.Set(false)

	// the settings hide the strokes and the bullet comments over the shared window
	st.inkOnShare.Set(false)
	tt.Advance(100 * time.Millisecond)
	img = tt.Image()
	if a := img.RGBAAt(int(320*scale), int(192*scale)).A; a != 0 {
		t.Errorf("strokes hidden, yet alpha %d where 阿花's ellipse is", a)
	}
	st.dmOnShare.Set(false)
	tt.Advance(100 * time.Millisecond)
	if o.showOn.Load() {
		t.Error("the overlay would still show over the shared window with nothing to show")
	}
	o.post(overlayNews{bullets: []ChatMessage{{From: "b", Danmaku: true, Text: "还在吗"}}})
	tt.Advance(100 * time.Millisecond)
	if len(o.flying)+len(o.waiting) != 0 {
		t.Errorf("hidden over the shared window, yet %d flying", len(o.flying)+len(o.waiting))
	}

	// back over a picture, which shows both whatever the shared window's settings
	o.onShare.Store(false)
	o.post(overlayNews{mode: true, bullets: []ChatMessage{{From: "b", Danmaku: true, Text: "换我来"}}})
	tt.Advance(100 * time.Millisecond)
	if want := fitVideo(640, 640); o.video != want || len(o.flying) != 1 {
		t.Errorf("over a picture: at %+v, want %+v; %d flying, want 1", o.video, want, len(o.flying))
	}
}

// TestSharerControls: while the user shares, the room offers the pen and the bullet comments over
// the shared window, and holds global hotkeys for them (Esc too while the pen is on), letting go of
// them once they do nothing.
func TestSharerControls(t *testing.T) {
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewController(dir, id)
	u := &coviewUI{ctrl: ctrl}
	u.hot.set = func(hotkey, bool) {} // the test holds none for real
	tt := ui.NewTester(u.view, 1280, 800)
	setShare := func(share *Share) {
		ctrl.mu.Lock()
		ctrl.token, ctrl.roomURL, ctrl.lastOK = "t", "http://127.0.0.1:1", time.Now()
		ctrl.state = &RoomState{Name: "周五电影夜", You: "a", Share: share, Members: []Member{{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明"}},
			Features: []string{featureChat, featureDanmaku, featureInk}}
		ctrl.mu.Unlock()
		u.refresh()
		tt.Advance(time.Second)
	}
	held := func() [3]bool { return [3]bool{u.hot.on[hkPen.id], u.hot.on[hkDanmaku.id], u.hot.on[hkEsc.id]} }
	setShare(&Share{Seq: 1, MemberID: "a", Title: "Elden Ring", Ready: true})
	for _, s := range []string{"你正在共享", "在共享的窗口上画", "关闭弹幕", "只在你的屏幕上显示"} {
		if !tt.HasText(s) {
			t.Errorf("sharing: no %q in %q", s, tt.Texts())
		}
	}
	if h := held(); h != [3]bool{true, true, false} {
		t.Errorf("sharing: hotkeys held %v, want the pen's and the bullet comments'", h)
	}
	if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
		f, err := os.Create(filepath.Join(shots, "sharer-controls.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, tt.Image())
		f.Close()
	}
	tt.Click("在共享的窗口上画")
	tt.Advance(100 * time.Millisecond)
	if !u.ov.penOn.Peek() || !tt.HasText("退出画笔") || !held()[2] {
		t.Errorf("pen button: on %v, Esc held %v", u.ov.penOn.Peek(), held()[2])
	}
	u.hotkey(hkEsc.id)
	tt.Advance(100 * time.Millisecond)
	if u.ov.penOn.Peek() || held()[2] {
		t.Errorf("Esc: pen %v, Esc still held %v", u.ov.penOn.Peek(), held()[2])
	}
	u.hotkey(hkPen.id)
	u.hotkey(hkDanmaku.id)
	tt.Advance(100 * time.Millisecond)
	if !u.ov.penOn.Peek() || u.ov.danmakuOn.Peek() || !tt.HasText("打开弹幕") {
		t.Errorf("hotkeys: pen %v, bullet comments %v", u.ov.penOn.Peek(), u.ov.danmakuOn.Peek())
	}
	u.ov.inkOnShare.Set(false) // 画笔 › 共享时显示在我的窗口上 off: no pen there either
	tt.Advance(100 * time.Millisecond)
	if u.ov.penOn.Peek() || tt.HasText("在共享的窗口上画") || held() != [3]bool{false, true, false} {
		t.Errorf("strokes hidden: pen %v, hotkeys %v", u.ov.penOn.Peek(), held())
	}
	u.ov.inkOnShare.Set(true)
	tt.Advance(100 * time.Millisecond)
	// another program holds Ctrl+Alt+P: Windows says so as CoView asks for it, and the page tells
	u.hot.taken(hkPen.id, false)
	u.hot.taken(hkDanmaku.id, true)
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("Ctrl+Alt+P 被别的程序占用了，在 CoView 里不起作用，请用按钮或共享工具栏。") || tt.HasText("按 Ctrl+Alt+P 开始画") {
		t.Errorf("hotkey lost: %q", tt.Texts())
	}
	setShare(nil) // the share ends
	if held() != [3]bool{} || tt.HasText("在共享的窗口上画") || u.hotLost.Peek() != 0 {
		t.Errorf("after the share: hotkeys %v, lost %b", held(), u.hotLost.Peek())
	}
	u.hot.taken(hkPen.id, false) // an answer from before it was let go
	tt.Advance(100 * time.Millisecond)
	if u.hotLost.Peek() != 0 {
		t.Errorf("a late answer marked a hotkey not held as lost: %b", u.hotLost.Peek())
	}
}

// TestInkGrows: another's line, which comes in pieces, grows smoothly from what it showed to all
// of it over about as long as the pieces take to come, never jumping back; a shape's far end
// glides; a line that comes whole, or done, shows at once.
func TestInkGrows(t *testing.T) {
	t0 := time.Unix(1000, 0)
	pts := [][2]float32{{0, 0}, {.1, 0}, {.2, 0}, {.3, 0}, {.4, 0}, {.5, 0}}
	free := func(n int) InkStroke { return InkStroke{ID: "c-1", Shape: "free", Pts: pts[:n]} }
	ends := func(s InkStroke) (int, [2]float32) { return len(s.Pts), s.Pts[len(s.Pts)-1] }
	l := &inkLine{}
	l.grow(free(3), t0, false)
	if n, z := ends(l.showing(t0)); n != 1 || z != pts[0] {
		t.Errorf("as it came: %d points to %v, want its first alone", n, z)
	}
	if n, z := ends(l.showing(t0.Add(inkPaceFirst / 2))); n != 2 || z != [2]float32{.05, 0} {
		t.Errorf("halfway: %d points to %v, want 2 to halfway to the second", n, z)
	}
	t1 := t0.Add(40 * time.Millisecond)
	before := l.showing(t1)
	l.grow(free(6), t1, false)
	after := l.showing(t1)
	if n, z := ends(after); n != len(before.Pts) || math.Abs(float64(z[0]-before.Pts[len(before.Pts)-1][0])) > 1e-5 {
		t.Errorf("as more came: %d points to %v, but showed %d to %v the moment before", n, z, len(before.Pts), before.Pts[len(before.Pts)-1])
	}
	if l.pace != 45*time.Millisecond {
		t.Errorf("pace %v, want 45ms: between the first's and the gap since", l.pace)
	}
	if n, _ := ends(l.showing(t1.Add(l.pace))); n != 6 {
		t.Errorf("a pace on: %d points, want all 6", n)
	}
	// a box: its far corner glides
	box := &inkLine{}
	box.grow(InkStroke{Shape: "rect", Pts: [][2]float32{{0, 0}, {.2, .2}}}, t0, false)
	if _, z := ends(box.showing(t0)); z != [2]float32{.2, .2} {
		t.Errorf("a new box shows to %v, want all of it", z)
	}
	box.grow(InkStroke{Shape: "rect", Pts: [][2]float32{{0, 0}, {.4, .4}}}, t0.Add(30*time.Millisecond), false)
	if _, z := ends(box.showing(t0.Add(30*time.Millisecond + box.pace/2))); math.Abs(float64(z[0]-.3)) > 1e-5 {
		t.Errorf("a box grown, halfway: its corner at %v, want .3", z)
	}
	// whole, or done when it first comes: at once
	for _, whole := range []bool{true, false} {
		l := &inkLine{}
		s := free(6)
		s.Done = !whole
		l.grow(s, t0, whole)
		if n, _ := ends(l.showing(t0)); n != 6 {
			t.Errorf("came whole %v, done %v: shows %d points, want 6", whole, s.Done, n)
		}
	}
}

// TestOverlayLongStroke: a line held down past inkMaxPoints goes on as a new one from where it
// got to; it once stopped there, and the user had to press again.
func TestOverlayLongStroke(t *testing.T) {
	var sent []InkStroke
	st := newOverlayState(Prefs{})
	o := newOverlay(st, func(s InkStroke) { sent = append(sent, s) }, nil)
	tt := ui.NewTester(o.view, 640, 400)
	st.penOn.Set(true)
	tt.Advance(100 * time.Millisecond)
	moves := 2*inkMaxPoints + 10
	at := func(i int) (float32, float32) { return 50 + float32(i%250)*2, 30 + float32(i/250)*3 }
	x, y := at(0)
	o.pointer(ui.PointerEvent{Kind: ui.PointerPress, X: x, Y: y})
	for i := 1; i <= moves; i++ {
		x, y := at(i)
		o.pointer(ui.PointerEvent{Kind: ui.PointerMove, X: x, Y: y})
	}
	o.pointer(ui.PointerEvent{Kind: ui.PointerRelease, X: x, Y: y})
	last := map[string]InkStroke{}
	var ids []string
	for _, s := range sent {
		if _, ok := last[s.ID]; !ok {
			ids = append(ids, s.ID)
		}
		last[s.ID] = s
	}
	if len(ids) != 3 {
		t.Fatalf("%d lines, want 3", len(ids))
	}
	total := 0
	for i, id := range ids {
		s := last[id]
		if !s.Done || len(s.Pts) > inkMaxPoints {
			t.Errorf("line %s: done %v, %d points", id, s.Done, len(s.Pts))
		}
		if i > 0 {
			prev := last[ids[i-1]]
			if s.Pts[0] != prev.Pts[len(prev.Pts)-1] {
				t.Errorf("line %s starts at %v, not where %s ended, %v", id, s.Pts[0], ids[i-1], prev.Pts[len(prev.Pts)-1])
			}
			total--
		}
		total += len(s.Pts)
	}
	if total != moves+1 {
		t.Errorf("%d points in all, want %d", total, moves+1)
	}
}
