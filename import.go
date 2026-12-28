package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/term"
)

var stdinReader = bufio.NewReader(os.Stdin)

func terminalANSI() bool {
	return term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb" &&
		(runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != "")
}

func terminalText(text, style string) string {
	if !terminalANSI() || os.Getenv("NO_COLOR") != "" {
		return text
	}
	return "\x1b[" + style + "m" + text + "\x1b[0m"
}

func walletBanner(isNew bool) {
	title, action := "解 锁 钱 包", "输入密码后按回车，自动打开面板"
	if isNew {
		title, action = "创 建 钱 包", "请记好新密码，导入账号时也要用"
	} else if noOpen {
		action = "输入密码后按回车，获取登录链接"
	}
	terminalBanner(title, action)
}

func terminalBanner(title, action string) {
	title = "TangBot    " + title
	const hint = "显示星号和位数，留空回车退出"
	const width = 40
	cols, _, _ := term.GetSize(int(os.Stdout.Fd()))
	fmt.Println()
	if cols > 0 && cols <= width+4 {
		fmt.Println(terminalText(title, "1"))
		fmt.Println(action)
		fmt.Println(hint)
		return
	}
	border := strings.Repeat("─", width)
	fmt.Println("  ╭" + border + "╮")
	for i, line := range []string{title, "", action, hint} {
		padding := width - 2 - promptWidth(line)
		if i == 0 {
			line = terminalText(line, "1")
		}
		fmt.Printf("  │  %s%s│\n", line, strings.Repeat(" ", max(0, padding)))
	}
	fmt.Println("  ╰" + border + "╯")
}

func passwordInput(label string) (string, error) {
	pw, err := readMasked(label, false)
	if err == nil && pw == "" {
		return "", context.Canceled
	}
	return pw, err
}

func askPassword(isNew bool) (string, error) {
	if !isNew {
		return passwordInput("钱包密码")
	}
	for {
		pw, err := passwordInput(fmt.Sprintf("新密码（至少 %d 个字符）", minPasswordChars))
		if err != nil {
			return "", err
		}
		if utf8.RuneCountInString(pw) < minPasswordChars {
			fmt.Println(terminalText("  密码太短，请重新设置。", "1;31"))
			continue
		}
		again, err := passwordInput("确认新密码")
		if err != nil {
			return "", err
		}
		if pw == again {
			return pw, nil
		}
		fmt.Println(terminalText("  两次密码不一致，请重新设置。", "1;31"))
	}
}

func openWalletAtStartup(ks *Keystore) error {
	if err := ks.Load(); err != nil {
		return err
	}
	isNew := ks.vault == nil
	walletBanner(isNew)
	for {
		pw, err := askPassword(isNew)
		if err != nil {
			return err
		}
		if isNew {
			return ks.createEmpty(pw)
		}
		err = ks.Unlock(pw)
		if err == errWalletPassword {
			fmt.Println(terminalText("  解锁失败", "1;31"), " 密码不正确或钱包文件已被改动，请核对后重试。")
			continue
		}
		if err == nil && !ks.hasAccounts() {
			ks.Lock()
		}
		return err
	}
}

func runAdd(kind, keyfile string) error {
	var role, action string
	switch kind {
	case "master":
		role, action = "主号", "每个钱包文件只能导入一个主号"
	case "member":
		role, action = "子号", "可连续添加多个子号"
	default:
		return fmt.Errorf("请用 -add master 或 -add member 导入。派生子号请在网页设置中操作")
	}
	terminalBanner(role+"操作", action)
	ks := NewKeystore(keyfile, 0)
	if err := ks.Load(); err != nil {
		return err
	}
	pw, err := askPassword(!ks.Exists())
	if err != nil {
		return err
	}

	added := 0
	for {
		fmt.Println("\n  助记词用空格分隔，留空回车结束。")
		secret, err := readMasked(role+"助记词或私钥", true)
		if err != nil {
			return err
		}
		if strings.TrimSpace(secret) == "" {
			break
		}

		fmt.Println("  " + secretInputSummary(secret))

		entry, err := parseSecret(secret, "")
		if err != nil {
			fmt.Printf("  ✗ %v\n", err)
			continue
		}
		key, addr, err := entry.resolve()
		wipeKey(key)
		if err != nil {
			fmt.Printf("  ✗ %v\n", err)
			continue
		}
		fmt.Printf("  → %s地址 %s\n", role, addr.Hex())
		fmt.Printf("  确认导入%s？(y/n) ", role)
		yn, _ := stdinReader.ReadString('\n')
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(yn)), "y") {
			fmt.Println("  跳过")
			continue
		}

		fmt.Print("  备注: ")
		label, _ := stdinReader.ReadString('\n')
		label = strings.TrimSpace(label)
		if label == "" {
			label = addr.Hex()[:10]
		}

		if err := ks.AddSeat(pw, kind, label, secret, ""); err != nil {
			fmt.Printf("  ✗ %v\n", err)
			continue
		}
		fmt.Printf("  ✓ 已加入%s %s\n", role, label)
		added++
		if kind == "master" {
			break
		}
	}
	fmt.Printf("\n  共加入 %d 个%s → %s\n", added, role, keyfile)
	return nil
}

func readHidden() (string, error) {
	if !term.IsTerminal(int(syscall.Stdin)) {
		return "", fmt.Errorf("需要交互式终端，无法保证隐藏输入，已停止；请在终端直接运行命令")
	}
	b, err := term.ReadPassword(int(syscall.Stdin))
	fmt.Println()
	if err != nil {
		wipe(b)
		return "", err
	}
	defer wipe(b)
	return strings.TrimSpace(string(b)), nil
}

func secretInputSummary(secret string) string {
	in := strings.TrimSpace(secret)
	if in == "" {
		return "未输入内容"
	}
	fields := strings.Fields(in)
	hex := strings.TrimPrefix(strings.TrimPrefix(in, "0x"), "0X")
	if len(fields) == 1 && (hex != in || isHex(hex) || utf8.RuneCountInString(in) >= 32) {
		return fmt.Sprintf("已输入私钥：%d 位（不含 0x，内容不显示）", utf8.RuneCountInString(hex))
	}
	return fmt.Sprintf("已输入助记词：%d 个单词（内容不显示）", len(fields))
}

func terminalImportCommands(keyfile string) map[string]string {
	exe, err := os.Executable()
	if err != nil {
		exe = "tangbot"
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	prefix := ""
	if runtime.GOOS == "windows" {
		prefix = "& "
		quote = func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	}
	command := prefix + quote(exe)
	if keyfile != defaultKeyfile() {
		command += " -keys " + quote(keyfile)
	}
	return map[string]string{
		"master": command + " -add master",
		"member": command + " -add member",
	}
}
