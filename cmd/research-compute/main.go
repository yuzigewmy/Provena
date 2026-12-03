package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"research-agent/internal/workbench"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8081", "计算节点监听的回环 IP 和端口")
	dataDir := flag.String("data-dir", "compute-data", "计算回执目录")
	name := flag.String("name", "配对计算节点", "工作台显示的节点名称")
	flag.Parse()

	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("计算节点须监听回环 IP 和端口。远程部署可在节点前配置 HTTPS 反向代理。")
	}
	worker, err := workbench.OpenComputeWorker(*dataDir, *name, os.Getenv("RESEARCH_COMPUTE_NODE_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	defer worker.Close()
	server := &http.Server{
		Addr:              *listen,
		Handler:           worker.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      25 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveDone := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-sigCtx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdownCtx); err != nil {
				_ = server.Close()
			}
		case <-serveDone:
		}
	}()
	log.Printf("计算节点监听 %s", listener.Addr())
	err = server.Serve(listener)
	close(serveDone)
	<-shutdownDone
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		_ = worker.Close()
		log.Fatal(err)
	}
}
