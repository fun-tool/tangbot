package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/term"
)

func promptWidth(text string) int {
	width := 0
	for _, r := range text {
		width++
		if r > 127 {
			width++
		}
	}
	return width
}

func inputMask(input []byte, secret bool, width int) string {
	if len(input) == 0 {
		return ""
	}
	size := utf8.RuneCount(input)
	trimmed := bytes.TrimSpace(input)
	n, unit := utf8.RuneCount(trimmed), "位"
	if secret {
		words := len(bytes.Fields(input))
		switch {
		case words > 1:
			n, unit = words, "词"
		case bytes.HasPrefix(trimmed, []byte("0x")), bytes.HasPrefix(trimmed, []byte("0X")):
			n -= 2
		case words == 1 && len(trimmed) != len(input) && n < 32:
			n, unit = 1, "词"
		}
	}
	count := fmt.Sprintf("  %d %s", n, unit)
	room := width - promptWidth(count)
	if room < 0 {
		return ""
	}
	if size > room && room >= 4 {
		return strings.Repeat("*", room-3) + "..." + count
	}
	return strings.Repeat("*", min(size, room)) + count
}

func readMasked(label string, secret bool) (value string, err error) {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(out) || !term.IsTerminal(in) {
		fmt.Print("  ", label, "（隐藏输入） › ")
		return readHidden()
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupt)
	state, err := term.MakeRaw(in)
	if err != nil {
		return "", fmt.Errorf("无法关闭终端回显，已停止输入：%w", err)
	}
	defer func() {
		if restoreErr := term.Restore(in, state); restoreErr != nil {
			value, err = "", restoreErr
		}
	}()
	if terminalANSI() {
		// Bracketed paste may contain newlines.
		fmt.Print("\x1b[?2004h")
		defer fmt.Print("\x1b[?2004l")
	}
	cols, _, _ := term.GetSize(out)
	if cols <= 0 {
		cols = 80
	}
	prompt := terminalText(" "+label+" ", "1;7")
	width := cols - promptWidth(label) - 11
	if width < 14 {
		fmt.Print(prompt, "\r\n  › ")
		width = cols - 5
	} else {
		fmt.Print("    ", prompt, "  › ")
	}
	// Restore the terminal before exiting on a signal, even if stdin is blocked.
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		v, e := readMaskedLine(secret, width)
		done <- result{v, e}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-interrupt:
		return "", context.Canceled
	}
}

func readMaskedLine(secret bool, width int) (string, error) {
	used := 0
	draw := func(mask string) {
		next := promptWidth(mask)
		extra := max(0, used-next)
		fmt.Print(strings.Repeat("\b", used), mask, strings.Repeat(" ", extra), strings.Repeat("\b", extra))
		used = next
	}
	defer func() {
		draw("")
		fmt.Print("\r\n")
	}()

	var packet [1024]byte
	defer wipe(packet[:])
	input := make([]byte, 0, 512)
	defer func() { wipe(input[:cap(input)]) }()
	var sequence [8]byte
	escape := sequence[:0]
	defer wipe(sequence[:])
	pasting := false
	for {
		n, err := os.Stdin.Read(packet[:])
		if err != nil {
			return "", err
		}
		for _, c := range packet[:n] {
			switch {
			case c == 3 || c == 4:
				return "", context.Canceled
			case c == 27:
				escape = append(escape[:0], c)
			case len(escape) > 0:
				if len(escape) < cap(escape) {
					escape = append(escape, c)
				}
				if (len(escape) == 2 && (c == '[' || c == 'O')) || (c >= '0' && c <= '?') {
					continue
				}
				switch string(escape) {
				case "\x1b[200~":
					pasting = true
				case "\x1b[201~":
					pasting = false
				}
				escape = escape[:0]
			case !pasting && (c == '\r' || c == '\n'):
				trimmed := bytes.TrimSpace(input)
				if !utf8.Valid(trimmed) || !secret && bytes.ContainsAny(trimmed, "\r\n") {
					return "", fmt.Errorf("输入无效，请检查编码或换行")
				}
				return string(trimmed), nil
			case c == 8 || c == 127:
				_, size := utf8.DecodeLastRune(input)
				wipe(input[len(input)-size:])
				input = input[:len(input)-size]
			case c == 21: // Ctrl+U
				wipe(input)
				input = input[:0]
			case c >= 32 || c == '\t' || c == '\r' || c == '\n':
				if len(input) == cap(input) {
					larger := make([]byte, len(input), 2*cap(input))
					copy(larger, input)
					wipe(input)
					input = larger
				}
				input = append(input, c)
			}
		}
		if utf8.Valid(input) {
			draw(inputMask(input, secret, width))
		}
	}
}
