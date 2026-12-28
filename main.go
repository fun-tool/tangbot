package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var noOpen bool

var defaultRPCs = []string{
	"https://rpc.anubispace.org",
	"https://rpc1.anubispace.org",
	"https://rpc2.anubispace.org",
	"https://rpc3.anubispace.org",
}

func main() {
	log.SetFlags(log.Ltime)

	const defaultAddr = "127.0.0.1:8930"
	addr := flag.String("addr", defaultAddr, "监听地址（只允许本机）")
	keyfile := flag.String("keys", defaultKeyfile(), "加密密钥文件")
	rpc := flag.String("rpc", "", "指定一个 RPC（留空用内置节点，自动切换）")
	promptRPC := flag.Bool("rpc-prompt", false, "在终端隐藏输入私有 RPC 地址，避免密钥出现在命令行")
	onlyRPC := flag.Bool("only-rpc", false, "只使用 -rpc 或 -rpc-prompt 指定的节点，不切换到内置节点")
	contract := flag.String("contract", "", "启动后自动载入这个合约地址")
	idle := flag.Duration("idle-lock", 10*time.Minute, "空闲多久自动上锁，任务运行时保持解锁，0 关闭自动锁")
	gwei := flag.Int64("gas-price", 12, "gas 价格（gwei），默认 12")
	flag.BoolVar(&noOpen, "no-open", false, "不要自动打开浏览器")
	addKind := flag.String("add", "", "在终端导入主号（master）或子号（member）")
	flag.Parse()
	explicitAddr := false
	flag.Visit(func(f *flag.Flag) { explicitAddr = explicitAddr || f.Name == "addr" })
	if *promptRPC {
		if *rpc != "" || *addKind != "" {
			log.Fatal("-rpc-prompt 不能与 -rpc 或 -add 同用")
		}
		fmt.Print("请输入完整 RPC 地址（隐藏输入）：")
		endpoint, err := readHidden()
		if err != nil || endpoint == "" {
			log.Fatal("未读取到 RPC 地址，请在交互终端重新输入")
		}
		*rpc = endpoint
	}
	if *onlyRPC && *rpc == "" {
		log.Fatal("-only-rpc 需要指定 -rpc 或 -rpc-prompt")
	}
	if *idle < 0 {
		log.Fatal("-idle-lock 不能为负")
	}

	if err := initializeVaultLocation(*keyfile); err != nil {
		log.Fatal(err)
	}
	absKeys, err := filepath.Abs(*keyfile)
	if err != nil {
		log.Fatal(err)
	}
	*keyfile = absKeys
	if *addKind != "" {
		if err := runAdd(*addKind, *keyfile); err != nil && err != context.Canceled {
			log.Fatalf("  %v", err)
		}
		return
	}

	releaseSystem, err := lockSystem(*keyfile)
	if err != nil {
		log.Fatal(err)
	}
	defer releaseSystem()

	rpcs := defaultRPCs
	if *rpc != "" {
		rpcs = append([]string{*rpc}, rpcs...)
		if *onlyRPC {
			rpcs = rpcs[:1]
		}
	}
	if *gwei < 12 {
		log.Fatalf("  gas 价格不能低于 12 gwei（程序下限），你给的是 %d", *gwei)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	chain := NewChain(rpcs, mainnetChainID)
	chain.SetGasPrice(new(big.Int).Mul(big.NewInt(*gwei), big.NewInt(1e9)))

	ks := NewKeystore(*keyfile, *idle)
	log.Printf("  钱包文件  %s", *keyfile)
	if err := openWalletAtStartup(ks); err != nil {
		if err == context.Canceled {
			return
		}
		log.Fatalf("  钱包未打开：%v", err)
	}
	if !ks.hasAccounts() {
		log.Print("  暂无账号，请在面板点「导入账号」。")
	} else if *idle > 0 {
		log.Printf("  钱包已解锁，空闲 %s 自动上锁。执行任务期间保持解锁。", *idle)
	} else {
		log.Print("  钱包已解锁，自动上锁已关闭。")
	}
	log.Print("  请保持此终端打开，按 Ctrl+C 退出。")
	st := NewState()
	log.Print("  正在检查 RPC 连接和区块高度…")
	if err := chain.checkStartupRPCs(ctx, func(kind, msg string) {
		log.Print("  ", msg)
		st.Logf(kind, "%s", msg)
	}); err != nil {
		ks.Lock()
		log.Fatal(err)
	}
	run := NewRunner(chain, ks, st)
	batch := NewBatch(run, st)
	srv, err := NewServer(ks, st, run, batch, chain)
	if err != nil {
		log.Fatalf("  起服务失败：%v", err)
	}

	listen := ListenAuto
	if explicitAddr {
		listen = Listen
	}
	ln, err := listen(*addr)
	if err != nil {
		log.Fatalf("  %v", err)
	}

	log.Printf("  环境      凌烟阁决 %s · chainId %d", Mainnet.Label, mainnetChainID)
	if noOpen {
		log.Printf("  以下登录链接仅供本机使用，请勿分享")
		fmt.Println("http://" + ln.Addr().String() + "/#t=" + srv.Token())
	} else {
		launch, err := newBrowserLaunch(ln.Addr().String())
		if err != nil {
			log.Fatal("创建本机登录页失败，请在可信终端用 -no-open 启动")
		}
		defer launch.close()
		srv.launch = launch
		log.Printf("  自动打开 http://%s/（登录链接一分钟内有效。手动打开请使用 -no-open）", ln.Addr())
		go openBrowser(launch.fileURL())
	}

	srv.startContract = *contract
	if srv.startContract == "" {
		srv.startContract = srv.settings.Get().Contract
	}
	go func() {
		actx, acancel := context.WithTimeout(ctx, time.Minute)
		defer acancel()
		srv.restoreConnection(actx)
	}()
	go run.pollEvery(ctx, 5*time.Second)
	go ks.AutoLockLoop(ctx, func(d time.Duration) {
		log.Printf("  空闲 %s，钱包已自动上锁。需要时点击网页「解锁」，再在此处输入密码。", d.Round(time.Second))
		st.Logf("warn", "空闲 %s，钱包已自动上锁", d.Round(time.Second))
	}, func() func() {
		if !st.TryBusy("自动锁定") {
			return nil
		}
		return st.Idle
	})

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      6 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("  服务退出：%v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Printf("  正在退出，锁定密钥文件")
	st.Close()
	batch.Stop()
	cancel()
	ks.Lock()
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	_ = httpSrv.Shutdown(sctx)
}
