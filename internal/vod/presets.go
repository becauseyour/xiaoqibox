package vod

// Preset 预置的苹果CMS 采集站（管理端可一键检测后导入）。
// 采集站变动频繁，这里只作为「起手可选清单」，导入前会逐个实测，不可用的自动跳过。
type Preset struct {
	Name string
	API  string
	Note string
}

// Presets 常见公开采集站清单。
var Presets = []Preset{
	{"非凡资源", "https://api.ffzyapi.com/api.php/provide/vod/", "量大，更新快"},
	{"量子资源", "https://cj.lziapi.com/api.php/provide/vod/", "老牌，稳定"},
	{"暴风资源", "https://bfzyapi.com/api.php/provide/vod/", "量大（有时不稳）"},
	{"索尼资源", "https://suoniapi.com/api.php/provide/vod/", "中等"},
	{"无尽资源", "https://api.wujinapi.me/api.php/provide/vod/", "中等"},
	{"电影天堂", "https://caiji.dyttzyapi.com/api.php/provide/vod/", "老片多"},
	{"红牛资源", "https://www.hongniuzy2.com/api.php/provide/vod/", "老片多"},
	{"魔都资源", "https://www.mdzyapi.com/api.php/provide/vod/", "中等"},
	{"天涯资源", "https://tyyszy.com/api.php/provide/vod/", "中等"},
	{"卧龙资源", "https://collect.wolongzyw.com/api.php/provide/vod/", "老片多"},
	{"闪电资源", "https://sdzyapi.com/api.php/provide/vod/", "中等"},
	{"百度云资源", "https://api.apibdzy.com/api.php/provide/vod/", "网盘类"},
	{"最大资源", "https://api.zuidapi.com/api.php/provide/vod/", "量大"},
}
