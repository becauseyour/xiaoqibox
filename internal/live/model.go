package live

import (
	"sort"
	"strings"
)

// Channel 一个直播频道（同一频道可能有多条线路）。
type Channel struct {
	Name     string `json:"name"`
	Group    string `json:"group"`               // 最终展示分组（策略处理后）
	RawGroup string `json:"raw_group,omitempty"` // 源里的原始 group-title（清洗后）
	URL      string `json:"url"`
	Logo     string `json:"logo,omitempty"`
	Source   string `json:"source,omitempty"`
	Latency  int    `json:"latency,omitempty"` // 毫秒，0 表示未测
}

// cleanRawGroup 清洗源里的原始分组名：去空白、过滤伪分组、限长。
func cleanRawGroup(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "更新时间") || strings.Contains(s, "公告") {
		return ""
	}
	// group-title 里常见 "央视/央视高清" 这种带斜杠的写法，取第一段更清爽
	if i := strings.IndexAny(s, "/|"); i > 0 {
		head := strings.TrimSpace(s[:i])
		if head != "" {
			s = head
		}
	}
	r := []rune(s)
	if len(r) > 20 {
		s = string(r[:20])
	}
	return s
}

// ApplyGroupStrategy 决定分组命名：
// 启用的自用源（非内置）贡献的原始分组数 >= 内置源贡献的大类分组数时，
// 自用源频道改用原始 group-title 作为分组名；否则全部沿用 Classify 大类。
// custom / builtin 为当前启用源的名称集合。
func ApplyGroupStrategy(channels []Channel, custom, builtin map[string]bool) []Channel {
	if len(custom) == 0 {
		return channels
	}
	customGroups := map[string]bool{}
	builtinGroups := map[string]bool{}
	for _, c := range channels {
		if custom[c.Source] && c.RawGroup != "" {
			customGroups[c.RawGroup] = true
		}
		if builtin[c.Source] && c.Group != "" {
			builtinGroups[c.Group] = true
		}
	}
	if len(customGroups) == 0 || len(customGroups) < len(builtinGroups) {
		return channels
	}
	out := make([]Channel, len(channels))
	copy(out, channels)
	for i := range out {
		if custom[out[i].Source] && out[i].RawGroup != "" {
			out[i].Group = out[i].RawGroup
		}
	}
	return out
}

// Group 分组。
type Group struct {
	Name     string    `json:"name"`
	Channels []Channel `json:"channels"`
}

// GroupOrder 分组展示顺序。
var GroupOrder = []string{"央视", "卫视", "地方", "港澳台", "体育", "电影", "纪录", "少儿", "特色", "其他"}

// groupTitleMap 把源里的 group-title 直接映射到大分组。
// 这是关键：源的 group-title 本身就很规整，比猜频道名可靠得多。
var groupTitleMap = []struct {
	KW    []string
	Group string
}{
	{[]string{"央视", "中央", "CCTV"}, "央视"},
	{[]string{"卫视"}, "卫视"},
	{[]string{"港澳", "港台", "台湾", "香港", "澳门"}, "港澳台"},
	{[]string{"体育", "运动"}, "体育"},
	{[]string{"电影", "剧场", "影院"}, "电影"},
	{[]string{"纪录", "记录", "纪实"}, "纪录"},
	{[]string{"儿童", "少儿", "动漫", "动画"}, "少儿"},
	{[]string{"春晚", "地方戏", "戏曲", "解说", "数字", "特色"}, "特色"},
	{[]string{"地方", "省内", "城市"}, "地方"},
	{[]string{"海外", "国际", "港澳台海外"}, "其他"},
}

// nameKeywords 频道名兜底规则（源没有 group-title 时用）。
var nameKeywords = []struct {
	KW    []string
	Group string
}{
	{[]string{"CCTV", "CGTN", "央视", "中央电视"}, "央视"},
	{[]string{"卫视"}, "卫视"},
	{[]string{"凤凰", "TVB", "澳视", "香港", "澳门", "台湾", "中天", "东森", "三立"}, "港澳台"},
	{[]string{"体育", "足球", "篮球", "NBA", "英超", "西甲"}, "体育"},
	{[]string{"电影", "剧场", "影院", "CHC"}, "电影"},
	{[]string{"纪录", "纪实", "探索", "国家地理"}, "纪录"},
	{[]string{"少儿", "卡通", "动漫", "动画", "儿童"}, "少儿"},
	{[]string{"春晚"}, "特色"},
}

var provinces = []string{
	"北京", "上海", "天津", "重庆", "河北", "山西", "辽宁", "吉林", "黑龙江",
	"江苏", "浙江", "安徽", "福建", "江西", "山东", "河南", "湖北", "湖南",
	"广东", "海南", "四川", "贵州", "云南", "陕西", "甘肃", "青海", "内蒙古",
	"广西", "西藏", "宁夏", "新疆", "深圳", "苏州", "南京", "杭州", "武汉",
	"成都", "西安", "广州", "厦门", "青岛", "大连", "宁波",
}

// Classify 判断频道归属分组：优先用 group-title，其次看频道名。
func Classify(name, groupTitle string) string {
	if g := matchGroup(groupTitle); g != "" {
		return g
	}
	return matchGroup(name)
}

func matchGroup(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	upper := strings.ToUpper(s)
	for _, rule := range groupTitleMap {
		for _, kw := range rule.KW {
			if strings.Contains(upper, strings.ToUpper(kw)) {
				return rule.Group
			}
		}
	}
	for _, rule := range nameKeywords {
		for _, kw := range rule.KW {
			if strings.Contains(upper, strings.ToUpper(kw)) {
				return rule.Group
			}
		}
	}
	for _, p := range provinces {
		if strings.Contains(s, p) {
			return "地方"
		}
	}
	return ""
}

// Normalize 归整频道名：去多余空格、去掉尾部“高清/HD”等修饰便于去重。
func Normalize(name string) string {
	n := strings.TrimSpace(name)
	n = strings.ReplaceAll(n, " ", "")
	n = strings.ReplaceAll(n, "\u3000", "")
	for _, suffix := range []string{"高清", "超清", "蓝光", "标清", "HD", "hd", "HD版"} {
		if strings.HasSuffix(n, suffix) && len(n) > len(suffix)+1 {
			n = strings.TrimSuffix(n, suffix)
		}
	}
	return n
}

// isBuiltinGroup 是否为内置大类分组（有固定展示顺序）。
func isBuiltinGroup(name string) bool {
	for _, g := range GroupOrder {
		if g == name {
			return true
		}
	}
	return false
}

// BuildGroups 把频道列表按分组归类并排序。
// 分组顺序规则：
//   - 启用了原始分组名（自定义源分组生效）时，按分组在源里首次出现的顺序排列；
//   - 否则内置大类按 GroupOrder 固定顺序，其余分组按首次出现顺序排列。
//
// 频道列表本身是按源拉取顺序拼起来的，所以「首次出现顺序」就是源里的分组顺序。
// 不再用 map 遍历决定分组顺序，避免每次启动顺序漂移。
func BuildGroups(channels []Channel) []Group {
	bucket := map[string][]Channel{}
	firstSeen := map[string]int{}
	seq := 0
	rawGroupsInUse := false
	for _, c := range channels {
		g := c.Group
		if g == "" {
			g = Classify(c.Name, "")
		}
		if g == "" {
			g = "其他"
		}
		c.Group = g
		if _, ok := firstSeen[g]; !ok {
			firstSeen[g] = seq
			seq++
		}
		// 自定义源的原始分组名被采用（且不是内置大类）→ 整体按源顺序展示。
		if c.RawGroup != "" && c.RawGroup == g && !isBuiltinGroup(g) {
			rawGroupsInUse = true
		}
		bucket[g] = append(bucket[g], c)
	}

	// 同分组内按频道名排序，名字相同的多条线路挨在一起。
	for _, list := range bucket {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Name == list[j].Name {
				return list[i].Latency < list[j].Latency
			}
			return list[i].Name < list[j].Name
		})
	}

	byFirstSeen := func(names []string) func(int, int) bool {
		return func(i, j int) bool { return firstSeen[names[i]] < firstSeen[names[j]] }
	}
	names := make([]string, 0, len(bucket))
	if rawGroupsInUse {
		for name := range bucket {
			names = append(names, name)
		}
		sort.Slice(names, byFirstSeen(names))
	} else {
		for _, name := range GroupOrder {
			if _, ok := bucket[name]; ok {
				names = append(names, name)
			}
		}
		rest := make([]string, 0)
		for name := range bucket {
			if !isBuiltinGroup(name) {
				rest = append(rest, name)
			}
		}
		sort.Slice(rest, byFirstSeen(rest))
		names = append(names, rest...)
	}

	out := make([]Group, 0, len(names))
	for _, name := range names {
		out = append(out, Group{Name: name, Channels: bucket[name]})
	}
	return out
}

// CountChannels 统计频道条目数与去重后的频道数。
func CountChannels(channels []Channel) (lines int, uniq int) {
	seen := map[string]bool{}
	for _, c := range channels {
		seen[Normalize(c.Name)] = true
	}
	return len(channels), len(seen)
}
