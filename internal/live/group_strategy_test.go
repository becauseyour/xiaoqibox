package live

import "testing"

func TestCleanRawGroup(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  央视  ", "央视"},
		{"央视/央视高清", "央视"},
		{"游戏|竞技", "游戏"},
		{"更新时间 2024-01-01", ""},
		{"公告", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := cleanRawGroup(c.in); got != c.want {
			t.Errorf("cleanRawGroup(%q)=%q, want %q", c.in, got, c.want)
		}
	}
}

func TestApplyGroupStrategy(t *testing.T) {
	custom := map[string]bool{"自建源": true}
	builtin := map[string]bool{"内置源-1": true}

	// 自用源原始分组数(3) >= 内置源分组数(1)：自用源改用原始分组名
	chs := []Channel{
		{Name: "CCTV1", Group: "央视", RawGroup: "央视", Source: "自建源"},
		{Name: "游戏频道", Group: "其他", RawGroup: "游戏", Source: "自建源"},
		{Name: "动漫频道", Group: "少儿", RawGroup: "动漫", Source: "自建源"},
		{Name: "CCTV2", Group: "央视", RawGroup: "央视", Source: "内置源-1"},
	}
	out := ApplyGroupStrategy(chs, custom, builtin)
	if out[0].Group != "央视" || out[1].Group != "游戏" || out[2].Group != "动漫" {
		t.Fatalf("自用源原始分组未生效: %+v", out)
	}
	if out[3].Group != "央视" {
		t.Fatal("内置源分组不应被改写")
	}

	// 自用源原始分组数(1) < 内置源分组数(2)：全部沿用 Classify 大类
	few := []Channel{
		{Name: "游戏频道", Group: "其他", RawGroup: "游戏", Source: "自建源"},
		{Name: "CCTV2", Group: "央视", RawGroup: "央视", Source: "内置源-1"},
		{Name: "湖南卫视", Group: "卫视", RawGroup: "卫视", Source: "内置源-1"},
	}
	out2 := ApplyGroupStrategy(few, custom, builtin)
	if out2[0].Group != "其他" {
		t.Fatalf("自用源分组不足时应沿用大类: %+v", out2)
	}

	// 没有启用的自用源：原样返回
	out3 := ApplyGroupStrategy(few, nil, builtin)
	if out3[0].Group != "其他" || out3[0].RawGroup != "游戏" {
		t.Fatal("无自用源时不应改动频道")
	}
}

func TestParseM3UKeepsRawGroup(t *testing.T) {
	text := `#EXTM3U
#EXTINF:-1 tvg-name="游戏频道" group-title="游戏",游戏频道
http://example.com/game.m3u8
#EXTINF:-1 tvg-name="央视一套" group-title="央视/综合",央视一套
http://example.com/cctv1.m3u8
`
	chs := ParseM3U(text, "自建源")
	if len(chs) != 2 {
		t.Fatalf("解析数量不对: %d", len(chs))
	}
	if chs[0].RawGroup != "游戏" {
		t.Fatalf("原始分组丢失: %q", chs[0].RawGroup)
	}
	if chs[1].RawGroup != "央视" {
		t.Fatalf("带斜杠的原始分组没清洗: %q", chs[1].RawGroup)
	}
	if chs[1].Group != "央视" {
		t.Fatalf("Classify 大类分组丢失: %q", chs[1].Group)
	}
}
