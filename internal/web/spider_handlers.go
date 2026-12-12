package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/spider"
	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// handleAdminSpiders 爬虫管理页：列出所有 JS/Python 爬虫脚本。
func (s *Server) handleAdminSpiders(c *Ctx) {
	all, _ := s.st.ListSites(false)
	list := make([]store.Site, 0, len(all))
	for _, x := range all {
		if x.Kind == store.SiteKindSpider {
			list = append(list, x)
		}
	}
	notice, errMsg := "", ""
	switch c.Query("ok") {
	case "saved":
		notice = "已保存"
	case "deleted":
		notice = "已删除"
	case "uploaded":
		notice = fmt.Sprintf("上传完成：新增/更新 %s 个，跳过 %s 个", c.Query("added"), c.Query("skipped"))
	case "github":
		notice = fmt.Sprintf("GitHub 导入完成：新增 %s 个，更新 %s 个", c.Query("added"), c.Query("updated"))
	}
	switch c.Query("err") {
	case "empty":
		errMsg = "名称和脚本内容不能为空"
	case "save":
		errMsg = "保存失败，请检查脚本内容"
	case "uploadfail":
		errMsg = "上传失败：文件过大或格式错误（单个脚本≤2MB，整包≤20MB）"
	case "nofile":
		errMsg = "没有选择文件"
	case "emptyrepo":
		errMsg = "请输入 GitHub 仓库地址"
	case "github":
		errMsg = "GitHub 导入失败：" + c.Query("msg")
	}
	data := map[string]any{
		"Spiders": list,
		"Total":   len(list),
		"Notice":  notice,
		"ErrMsg":  errMsg,
		"Runtime": map[string]bool{
			"js": s.spiderRT.HasRuntime("js"),
			"py": s.spiderRT.HasRuntime("py"),
		},
	}
	s.render(c, "admin_spiders", data)
}

// handleAdminSpiderEdit 新建/编辑爬虫。
func (s *Server) handleAdminSpiderEdit(c *Ctx) {
	id := parseID(c.Query("id"))
	var site *store.Site
	if id > 0 {
		if x, err := s.st.SiteByID(id); err == nil && x.Kind == store.SiteKindSpider {
			site = x
		}
	}
	if site == nil {
		site = &store.Site{Kind: store.SiteKindSpider, Lang: "js", Enabled: true}
	}
	data := map[string]any{
		"Site":     site,
		"Template": spiderTemplate(site.Lang),
		"Runtime": map[string]bool{
			"js": s.spiderRT.HasRuntime("js"),
			"py": s.spiderRT.HasRuntime("py"),
		},
	}
	s.render(c, "admin_spider_edit", data)
}

// handleAdminSpiderSave 保存爬虫。
func (s *Server) handleAdminSpiderSave(c *Ctx) {
	id := parseID(c.Form("id"))
	name := strings.TrimSpace(c.Form("name"))
	script := c.Form("script")
	lang := c.Form("lang")
	if name == "" || strings.TrimSpace(script) == "" {
		http.Redirect(c.W, c.R, "/admin/spiders/edit?id="+fmt.Sprint(id)+"&err=empty", http.StatusFound)
		return
	}
	x := &store.Site{
		ID:        id,
		Name:      name,
		API:       "",
		Enabled:   c.Form("enabled") == "1",
		Kind:      store.SiteKindSpider,
		Lang:      lang,
		Script:    script,
		Ext:       strings.TrimSpace(c.Form("ext")),
		ParseAPI:  c.Form("parse_api"),
		ParseSign: c.Form("parse_sign"),
		ParseKey:  c.Form("parse_key"),
	}
	// 编辑时保留来源与版本信息，否则 GitHub 来源会因为一次手动编辑而丢失追踪。
	if id > 0 {
		if old, err := s.st.SiteByID(id); err == nil {
			x.Source, x.SourceURL = old.Source, old.SourceURL
			x.SourcePath, x.SourceRef = old.SourcePath, old.SourceRef
			x.UpdatedAt, x.Sort = old.UpdatedAt, old.Sort
			x.ScriptSHA = old.ScriptSHA
			if old.Script != script {
				x.ScriptSHA = spider.ContentSHA(script)
			}
		}
	}
	if x.ScriptSHA == "" {
		x.ScriptSHA = spider.ContentSHA(script)
	}
	if err := s.st.SaveSite(x); err != nil {
		http.Redirect(c.W, c.R, "/admin/spiders/edit?id="+fmt.Sprint(id)+"&err=save", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/spiders?ok=saved", http.StatusFound)
}

// handleAdminSpiderDelete 删除爬虫。
func (s *Server) handleAdminSpiderDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	if x, err := s.st.SiteByID(id); err == nil && x.Kind == store.SiteKindSpider {
		_ = s.st.DeleteSite(id)
	}
	http.Redirect(c.W, c.R, "/admin/spiders?ok=deleted", http.StatusFound)
}

// handleAdminSpiderToggle 启用/停用。
func (s *Server) handleAdminSpiderToggle(c *Ctx) {
	id := parseID(c.Form("id"))
	on := c.Form("enabled") == "1"
	if x, err := s.st.SiteByID(id); err == nil && x.Kind == store.SiteKindSpider {
		x.Enabled = on
		_ = s.st.SaveSite(x)
	}
	http.Redirect(c.W, c.R, "/admin/spiders", http.StatusFound)
}

// handleAdminSpiderTest 测试台：按方法执行脚本，返回原始结构 + 解析后的结构。
//
// 这是「测试」的核心：既给脚本作者看原始 JSON，也让普通用户直观看到
// 能不能拉到片单、线路和播放地址。
func (s *Server) handleAdminSpiderTest(c *Ctx) {
	method := c.Form("method")
	if method == "" {
		method = c.Query("method")
	}
	if method == "" {
		method = "home"
	}
	script := c.Form("script")
	lang := c.Form("lang")
	ext := c.Form("ext")
	id := parseID(c.Form("id"))

	// 没传脚本就从库里读（列表页快速测试）
	if strings.TrimSpace(script) == "" && id > 0 {
		if x, err := s.st.SiteByID(id); err == nil {
			script, lang, ext = x.Script, x.Lang, x.Ext
		}
	}
	if strings.TrimSpace(script) == "" {
		writeJSON(c, 200, map[string]any{"ok": false, "msg": "脚本内容为空"})
		return
	}

	params := map[string]any{}
	switch method {
	case "home":
		params["page"] = 1
	case "category":
		params["categoryId"] = coalesce(c.Form("category_id"), "1")
		params["page"] = 1
	case "search":
		params["keyword"] = coalesce(c.Form("keyword"), "庆余年")
		params["wd"] = params["keyword"]
		params["page"] = 1
	case "detail":
		params["videoId"] = c.Form("video_id")
		params["id"] = params["videoId"]
	case "play":
		params["playId"] = c.Form("play_id")
		params["flag"] = c.Form("flag")
	}

	name := coalesce(c.Form("name"))
	if name == "" {
		name = "test"
	}
	sp := &vod.SpiderSite{
		RT:      s.spiderRT,
		Script:  script,
		Lang:    lang,
		Ext:     ext,
		Name:    name,
		BaseURL: s.PublicBase(),
	}

	start := time.Now()
	res, err := sp.Raw(c.R.Context(), method, params)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(c, 200, map[string]any{
			"ok": false, "msg": err.Error(), "elapsed_ms": elapsed,
			"logs": "",
		})
		return
	}
	out := map[string]any{
		"ok":         res.Success,
		"msg":        res.Error,
		"data":       json.RawMessage(res.Data),
		"elapsed_ms": elapsed,
		"logs":       res.Logs,
		"summary":    summarizeSpider(method, res.Data),
	}
	writeJSON(c, 200, out)
}

func coalesce(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// summarizeSpider 把脚本返回概括成一句话，便于快速判断通不通。
func summarizeSpider(method string, data json.RawMessage) string {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return "返回内容不是对象"
	}
	num := func(k string) int {
		if l, ok := root[k].([]any); ok {
			return len(l)
		}
		return 0
	}
	switch method {
	case "home":
		msg := fmt.Sprintf("分类 %d 个，列表 %d 条", num("class"), num("list"))
		if num("class") == 0 && num("list") == 0 {
			return msg + "（首页为空，检查脚本或站点是否可用）"
		}
		return msg
	case "category", "search":
		return fmt.Sprintf("返回 %d 条", num("list"))
	case "detail":
		list, _ := root["list"].([]any)
		if len(list) == 0 {
			return "没有详情数据"
		}
		first, _ := list[0].(map[string]any)
		srcs, _ := first["vod_play_sources"].([]any)
		if len(srcs) == 0 {
			pu, _ := first["vod_play_url"].(string)
			if pu == "" {
				return "详情里没有播放地址"
			}
			return fmt.Sprintf("线路 1 组（旧格式），片名 %v", first["vod_name"])
		}
		eps := 0
		for _, s := range srcs {
			if m, ok := s.(map[string]any); ok {
				if e, ok := m["episodes"].([]any); ok {
					eps += len(e)
				}
			}
		}
		return fmt.Sprintf("线路 %d 条，共 %d 集", len(srcs), eps)
	case "play":
		if u, ok := root["url"].(string); ok && u != "" {
			return "直链：" + u
		}
		if us, ok := root["urls"].([]any); ok && len(us) > 0 {
			if m, ok := us[0].(map[string]any); ok {
				if u, ok := m["url"].(string); ok {
					return "播放地址：" + u
				}
			}
		}
		return "没有返回播放地址"
	}
	return ""
}

// spiderTemplate 新建爬虫时的骨架代码（可直接跑通，改改就能用）。
func spiderTemplate(lang string) string {
	if strings.EqualFold(lang, "py") {
		return pySkeleton
	}
	return jsSkeleton
}

const jsSkeleton = `// @name 我的爬虫
// @description 最小可运行模板：把 SITE 换成你的站点接口即可
const OmniBox = require("omnibox_sdk");

const SITE = "https://api.example.com/api.php/provide/vod/";

async function api(params) {
  const qs = new URLSearchParams(params).toString();
  const res = await OmniBox.request(SITE + "?" + qs, { method: "GET" });
  if (res.statusCode !== 200) throw new Error("HTTP " + res.statusCode);
  return JSON.parse(res.body);
}

async function home(params, context) {
  const d = await api({ ac: "list", pg: "1" });
  return {
    class: (d.class || []).map(c => ({ type_id: String(c.type_id), type_name: c.type_name })),
    list: (d.list || []).map(v => ({
      vod_id: String(v.vod_id),
      vod_name: v.vod_name,
      vod_pic: v.vod_pic,
      vod_remarks: v.vod_remarks,
      vod_year: v.vod_year,
      type_name: v.type_name,
    })),
  };
}

async function category(params, context) {
  const d = await api({ ac: "videolist", t: params.categoryId, pg: String(params.page || 1) });
  return { page: Number(d.page) || 1, pagecount: Number(d.pagecount) || 1, total: Number(d.total) || 0,
    list: (d.list || []).map(v => ({ vod_id: String(v.vod_id), vod_name: v.vod_name, vod_pic: v.vod_pic, vod_remarks: v.vod_remarks })) };
}

async function search(params, context) {
  const d = await api({ ac: "list", wd: params.keyword || params.wd });
  return { page: 1, pagecount: 1, total: (d.list || []).length,
    list: (d.list || []).map(v => ({ vod_id: String(v.vod_id), vod_name: v.vod_name, vod_pic: v.vod_pic })) };
}

async function detail(params, context) {
  const d = await api({ ac: "detail", ids: params.videoId });
  const out = (d.list || []).map(v => {
    const sources = [];
    const froms = String(v.vod_play_from || "").split("$$$");
    const urls = String(v.vod_play_url || "").split("$$$");
    urls.forEach((block, i) => {
      const episodes = block.split("#").filter(Boolean).map((item, j) => {
        const p = item.split("$");
        return { name: p.length > 1 ? p[0] : "第" + (j + 1) + "集", playId: p.length > 1 ? p[1] : p[0] };
      });
      if (episodes.length) sources.push({ name: froms[i] || ("线路" + (i + 1)), episodes });
    });
    return { vod_id: String(v.vod_id), vod_name: v.vod_name, vod_pic: v.vod_pic,
      vod_year: v.vod_year, vod_area: v.vod_area, vod_content: v.vod_content,
      type_name: v.type_name, vod_play_sources: sources };
  });
  return { list: out };
}

async function play(params, context) {
  // playId 就是详情里给的地址；直链直接返回，需要解析的交给站点配置里的解析服务
  return { urls: [{ name: "播放", url: params.playId }], flag: params.flag || "", header: {}, parse: 0 };
}

const runner = require("spider_runner");
runner.run({ home, category, search, detail, play });
`

const pySkeleton = `# -*- coding: utf-8 -*-
# @name 我的爬虫（Python）
# 最小可运行模板：把 SITE 换成你的站点接口即可
import json
from urllib.parse import urlencode

from spider_runner import run, OmniBox

SITE = "https://api.example.com/api.php/provide/vod/"


async def api(params):
    url = SITE.rstrip("/") + "?" + urlencode(params)
    res = await OmniBox.request(url, {"method": "GET"})
    if res.get("statusCode") != 200:
        raise RuntimeError("HTTP %s" % res.get("statusCode"))
    return json.loads(res.get("body") or "{}")


async def home(params, context):
    d = await api({"ac": "list", "pg": "1"})
    return {
        "class": [{"type_id": str(c.get("type_id")), "type_name": c.get("type_name")} for c in (d.get("class") or [])],
        "list": [{
            "vod_id": str(v.get("vod_id")),
            "vod_name": v.get("vod_name"),
            "vod_pic": v.get("vod_pic"),
            "vod_remarks": v.get("vod_remarks"),
            "vod_year": v.get("vod_year"),
            "type_name": v.get("type_name"),
        } for v in (d.get("list") or [])],
    }


async def category(params, context):
    d = await api({"ac": "videolist", "t": params.get("categoryId"), "pg": str(params.get("page") or 1)})
    return {"page": 1, "pagecount": 1, "total": len(d.get("list") or []),
            "list": [{"vod_id": str(v.get("vod_id")), "vod_name": v.get("vod_name"),
                      "vod_pic": v.get("vod_pic"), "vod_remarks": v.get("vod_remarks")} for v in (d.get("list") or [])]}


async def search(params, context):
    kw = params.get("keyword") or params.get("wd")
    d = await api({"ac": "list", "wd": kw})
    return {"page": 1, "pagecount": 1, "total": len(d.get("list") or []),
            "list": [{"vod_id": str(v.get("vod_id")), "vod_name": v.get("vod_name"),
                      "vod_pic": v.get("vod_pic")} for v in (d.get("list") or [])]}


async def detail(params, context):
    d = await api({"ac": "detail", "ids": params.get("videoId")})
    out = []
    for v in (d.get("list") or []):
        sources = []
        froms = str(v.get("vod_play_from") or "").split("$$$")
        for i, block in enumerate(str(v.get("vod_play_url") or "").split("$$$")):
            eps = []
            for j, item in enumerate([x for x in block.split("#") if x]):
                p = item.split("$")
                eps.append({"name": p[0] if len(p) > 1 else "第%d集" % (j + 1),
                            "playId": p[1] if len(p) > 1 else p[0]})
            if eps:
                sources.append({"name": froms[i] if i < len(froms) and froms[i] else "线路%d" % (i + 1),
                                "episodes": eps})
        out.append({"vod_id": str(v.get("vod_id")), "vod_name": v.get("vod_name"),
                    "vod_pic": v.get("vod_pic"), "vod_year": v.get("vod_year"),
                    "vod_area": v.get("vod_area"), "vod_content": v.get("vod_content"),
                    "type_name": v.get("type_name"), "vod_play_sources": sources})
    return {"list": out}


async def play(params, context):
    return {"urls": [{"name": "播放", "url": params.get("playId")}],
            "flag": params.get("flag") or "", "header": {}, "parse": 0}


run({"home": home, "category": category, "search": search, "detail": detail, "play": play})
`
