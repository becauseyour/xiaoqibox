package live

import (
	"sort"
	"strings"
)

// Channel 一个直播频道（同一频道可能有多条线路）。
type Channel struct {
	Name    string `json:"name"`
	Group   string `json:"group"`
	URL     string `json:"url"`
	Logo    string `json:"logo,omitempty"`
	Source  string `json:"source,omitempty"`
	Latency int    `json:"latency,omitempty"` // 毫秒，0 表示未测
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

// BuildGroups 把频道列表按分组归类并排序。
func BuildGroups(channels []Channel) []Group {
	bucket := map[string][]Channel{}
	for _, c := range channels {
		g := c.Group
		if g == "" {
			g = Classify(c.Name, "")
		}
		if g == "" {
			g = "其他"
		}
		c.Group = g
		bucket[g] = append(bucket[g], c)
	}
	out := make([]Group, 0, len(bucket))
	for _, name := range GroupOrder {
		list, ok := bucket[name]
		if !ok || len(list) == 0 {
			continue
		}
		// 同分组内按频道名排序，名字相同的多条线路挨在一起
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Name == list[j].Name {
				return list[i].Latency < list[j].Latency
			}
			return list[i].Name < list[j].Name
		})
		out = append(out, Group{Name: name, Channels: list})
		delete(bucket, name)
	}
	// 未在预设顺序里的分组放最后
	for name, list := range bucket {
		if len(list) == 0 {
			continue
		}
		out = append(out, Group{Name: name, Channels: list})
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
