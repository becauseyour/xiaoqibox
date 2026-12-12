package vod

// ParsePreset 解析服务示例条目。
//
// 说明：TVBox 生态里的「解析接口」大多是第三方甚至个人站点维护的，寿命很短。
// 项目里不预置具体地址（预置了也很快失效，反而误导），只提供签名方式的说明；
// 具体地址由用户自己填，管理端点「测试解析」会真实发一次请求判定。
type ParsePreset struct {
	Name string
	Mode SignMode
	Desc string
}

// ParseSignModes 四种常见签名方式，按 TVBox 客户端的约定。
var ParseSignModes = []ParsePreset{
	{"不签名", SignNone, "直接 GET {解析地址}?url=播放地址"},
	{"access", SignAccess, "额外带 access=<播放地址>，部分服务把它当作已签名的校验串"},
	{"md5", SignMD5, "sign=md5(参数按字典序拼接 + 密钥)，密钥末尾加 ! 表示附时间戳、加 * 表示密钥放前面"},
	{"token", SignToken, "固定带 token=<密钥>"},
}
