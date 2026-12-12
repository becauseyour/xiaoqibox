package epg

import (
	"context"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const sample1 = `<?xml version="1.0" encoding="UTF-8"?>
<tv><channel id="c1"><display-name>CCTV-1</display-name></channel>
<programme start="20260101120000 +0800" stop="20260101130000 +0800" channel="c1"><title>新闻</title></programme>
</tv>`

const sample2 = `<?xml version="1.0" encoding="UTF-8"?>
<tv><channel id="c2"><display-name>湖南卫视</display-name></channel>
<programme start="20260101120000 +0800" stop="20260101130000 +0800" channel="c2"><title>综艺</title></programme>
</tv>`

func TestInnerTV(t *testing.T) {
	got := string(innerTV([]byte(sample1)))
	if !strings.Contains(got, `<channel id="c1">`) || !strings.Contains(got, "</programme>") {
		t.Fatalf("innerTV 没取到节点: %q", got)
	}
	if strings.Contains(got, "<tv>") || strings.Contains(got, "</tv>") {
		t.Fatalf("innerTV 应剥掉外层 tv: %q", got)
	}
	if innerTV([]byte("<html>nope</html>")) != nil {
		t.Fatal("非 XMLTV 应返回 nil")
	}
}

func TestGetCacheAndGzip(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write([]byte(sample1))
		_ = gz.Close()
	}))
	defer srv.Close()

	c := New()
	url := srv.URL + "/epg.xml.gz"
	b1, err := c.Get(context.Background(), url)
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if !strings.Contains(string(b1), "CCTV-1") {
		t.Fatalf("没解压出内容: %q", b1)
	}
	if _, err := c.Get(context.Background(), url); err != nil {
		t.Fatalf("第二次 Get 失败: %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("缓存没生效，请求了 %d 次", n)
	}
}

func TestMerge(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/a.xml", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(sample1)) })
	mux.HandleFunc("/b.xml", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(sample2)) })
	mux.HandleFunc("/bad.xml", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := New()
	out, ok, err := c.Merge(context.Background(), []string{srv.URL + "/a.xml", srv.URL + "/bad.xml", srv.URL + "/b.xml"})
	if err != nil {
		t.Fatalf("合并失败: %v", err)
	}
	if ok != 2 {
		t.Fatalf("应成功合并 2 个，实际 %d", ok)
	}
	s := string(out)
	if strings.Count(s, "<channel") != 2 || strings.Count(s, "</tv>") != 1 {
		t.Fatalf("合并结果不对: %s", s)
	}
	if !strings.HasPrefix(s, "<?xml") {
		t.Fatal("缺少 XML 声明")
	}
	if _, _, err := c.Merge(context.Background(), []string{srv.URL + "/bad.xml"}); err == nil {
		t.Fatal("全部失败时应报错")
	}
}

func TestProbeURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(sample1))
	}))
	defer srv.Close()

	c := New()
	p := c.ProbeURL(context.Background(), srv.URL+"/ok.xml")
	if !p.OK || p.Channels != 1 || p.Programs != 1 || len(p.Sample) != 1 || p.Sample[0] != "CCTV-1" {
		t.Fatalf("探测结果不对: %+v", p)
	}
	bad := c.ProbeURL(context.Background(), srv.URL+"/missing.xml")
	if bad.OK || bad.Err == "" {
		t.Fatalf("404 应判定失败: %+v", bad)
	}
}
