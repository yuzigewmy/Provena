package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"research-agent/internal/workbench"
	webassets "research-agent/web"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "loopback IP address and port")
	dataDir := flag.String("data-dir", "data", "directory for the workspace database")
	provenaDir := flag.String("provena-dir", "", "isolated .provena directory for bundled codex/claude/cc-switch (defaults to PROVENA_HOME or ./.provena)")
	webDir := flag.String("web-dir", "", "override the bundled or default Web build directory")
	restore := flag.String("restore", "", "将工作区 ZIP 恢复到 --data-dir 指定的新目录")
	flag.Parse()

	restoreRequested := false
	flag.Visit(func(option *flag.Flag) { restoreRequested = restoreRequested || option.Name == "restore" })
	if restoreRequested {
		if *restore == "" {
			log.Fatal("请为 --restore 指定工作区备份文件。")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		err := workbench.RestoreWorkspace(ctx, *restore, *dataDir)
		stop()
		if err != nil {
			log.Fatalf("恢复工作区失败：%v", err)
		}
		log.Printf("工作区已恢复至 %s。", *dataDir)
		return
	}
	if err := run(*listen, *dataDir, *provenaDir, *webDir); err != nil {
		log.Fatal(err)
	}
}

func run(address, dataDir, provenaDir, webDir string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("listen address must be a loopback IP and port, got %q", address)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()

	store, err := workbench.Open(dataDir)
	if err != nil {
		return err
	}
	defer store.Close()

	var computeNode *workbench.ComputeNode
	if nodeURL, nodeToken := os.Getenv("RESEARCH_COMPUTE_NODE_URL"), os.Getenv("RESEARCH_COMPUTE_NODE_TOKEN"); nodeURL != "" || nodeToken != "" {
		computeNode, err = workbench.NewComputeNode(nodeURL, nodeToken)
		if err != nil {
			return err
		}
	}

	// Provena v1.2+ executes exclusively via built-in dual CLIs (.provena/runtime/{claude-cli,codex-cli})
	// coordinated by the isolated CC-Switch control plane inside .provena/.
	isoRoot := provenaDir
	if isoRoot == "" {
		isoRoot = os.Getenv("PROVENA_HOME")
	}
	if isoRoot == "" {
		isoRoot = ".provena"
	}
	execBridge, err := workbench.NewExecutorBridge(store, isoRoot, "", "http://"+listener.Addr().String())
	if err != nil {
		return fmt.Errorf("init CLI executor & CC-Switch bridge: %w", err)
	}
	defer execBridge.Close()

	webFS, err := webassets.Files(webDir)
	if err != nil {
		return fmt.Errorf("open Web assets: %w", err)
	}
	runScriptPath := resolveRunScriptPath()
	handler := workbench.NewDynamicHandler(store, webFS, workbench.HandlerConfig{
		ComputeNode:        computeNode,
		ExecutorBridge:     execBridge,
		WordPython:         os.Getenv("RESEARCH_WORD_PYTHON"),
		ScriptPython:       os.Getenv("RESEARCH_SCRIPT_PYTHON"),
		SurveyPython:       os.Getenv("RESEARCH_SURVEY_PYTHON"),
		SoftwarePDFFont:    os.Getenv("RESEARCH_PDF_FONT"),
		LatexBin:           os.Getenv("RESEARCH_LATEX_BIN"),
		WebPushPublicKey:   os.Getenv("RESEARCH_WEBPUSH_PUBLIC_KEY"),
		WebPushPrivateKey:  os.Getenv("RESEARCH_WEBPUSH_PRIVATE_KEY"),
		WebPushSubject:     os.Getenv("RESEARCH_WEBPUSH_SUBJECT"),
		DocxRenderer:       os.Getenv("RESEARCH_DOCX_RENDERER"),
	}, "", runScriptPath)
	if err := store.ResumeQueuedTasks(context.Background(), nil); err != nil {
		return err
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return sigCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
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
	log.Printf("Listening at http://%s", listener.Addr())
	err = server.Serve(listener)
	close(serveDone)
	<-shutdownDone
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func resolveRunScriptPath() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "run.sh"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "dist", "run.sh"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}
