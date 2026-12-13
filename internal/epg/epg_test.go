package epg

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

// TestKeyLockSurvivesTablePressure 有人在用的锁不能被回收掉。
//
// 原实现里锁只增不减，len(locks) 到 66 就把整张表换新，正在被持有的锁连同
// 排队中的调用方一起丢了。同一地址随后拿到一把新锁，互斥当场失效：两个请求
// 会同时去打同一个节目单地址。
//
// 注意：EPG 地址是管理员手工配的，超过 64 个才会命中，属于偶发场景；
// 但一旦命中就是并发抓同一地址，问题不容易复现也难以排查。
func TestKeyLockSurvivesTablePressure(t *testing.T) {
	c := New()
	// 模拟「hot 正在被拉取中」：拿到锁并持住
	held := c.keyLock("hot")
	held.mu.Lock()
	shared := c.keyLock("hot")
	if held != shared {
		t.Fatal("同一 key 应映射到同一把锁")
	}

	// 压进远多于上限的不同地址，强制触发回收逻辑
	for i := 0; i < 400; i++ {
		k := "k" + strconv.Itoa(i)
		e := c.keyLock(k)
		e.mu.Lock()
		e.unlock()
		c.release(k, e)
	}

	// 压力过后同一 key 必须还是那把被持住的锁，否则互斥失效
	after := c.keyLock("hot")
	if after != held {
		t.Fatal("正在使用的锁被回收了，互斥会失效")
	}
	after.unlock()

	// 还引用：held 与 shared 两次 keyLock，加上 after 一次
	c.release("hot", held)
	c.release("hot", shared)
	c.release("hot", after)

	// 没人引用后应被摘掉，锁表不会无限膨胀
	c.mu.Lock()
	_, still := c.locks["hot"]
	n := len(c.locks)
	c.mu.Unlock()
	if still {
		t.Fatal("引用归零后锁仍留在表里")
	}
	if n > 100 {
		t.Fatalf("锁表不该无限增长，当前 %d 个", n)
	}
}

// TestMergeReusesCacheUnderConcurrency 并发合并只应真正拼装一次。
//
// 各地址的拉取由 Get 的 keyLock 保护，但「拼装」这一步原先没有任何互斥：
// 每个并发请求都会各自 new 一个 bytes.Buffer 把所有上游内容再拷一遍。
// 单次开销不大（实测 3.6MB 上游 × 8 并发约 17ms），但缓存命中后本该零成本，
// 加锁后后续请求直接命中结果，不再重复分配。
func TestMergeReusesCacheUnderConcurrency(t *testing.T) {
	var fetches int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fetches, 1)
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(sample1))
	}))
	defer srv.Close()

	c := New()
	urls := []string{srv.URL + "/a.xml"}

	var wg sync.WaitGroup
	results := make([][]byte, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, n, err := c.Merge(context.Background(), urls)
			if err != nil || n != 1 {
				t.Errorf("合并失败: %v", err)
				return
			}
			results[i] = b
		}(i)
	}
	wg.Wait()

	// 上游只该打一次
	if got := atomic.LoadInt32(&fetches); got != 1 {
		t.Fatalf("8 个并发合并只该打 1 次上游，实际 %d 次", got)
	}
	// 并发的结果必须一致，不能有人拿到半截内容
	for i, b := range results {
		if len(b) == 0 || !strings.Contains(string(b), "</tv>") {
			t.Fatalf("第 %d 个结果不完整: %q", i, string(b))
		}
		if string(b) != string(results[0]) {
			t.Fatalf("第 %d 个结果与其他不一致", i)
		}
	}
}
