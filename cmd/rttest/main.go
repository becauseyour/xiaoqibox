package main

import (
	"fmt"
	"os"

	"github.com/becauseyour/xiaoqibox/internal/spider"
)

func main() {
	r := spider.NewRuntime(spider.Config{Dir: "/tmp/xqspider"})
	os.MkdirAll("/tmp/xqspider", 0o755)
	for k, v := range r.SelfTest() {
		fmt.Printf("%-6s %s\n", k, v)
	}
}
