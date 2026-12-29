package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// config holds the few things a user can change. It is read for every transfer,
// so a change also applies to windows that are already open.
type config struct {
	askAbove   int64 // ask before sending more than this many bytes; 0 never asks
	keepDays   int   // delete sent files from the server after this; 0 keeps them
	offerSetup bool  // ask to add the key when connecting to a server without it
}

var defaults = config{askAbove: 2 << 30, keepDays: 7, offerSetup: true}

var configPath = func() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "sshdrop", "config"), err
}

func loadConfig() config {
	c := defaults
	p, err := configPath()
	if err != nil {
		return c
	}
	b, _ := os.ReadFile(p)
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			c.set(strings.TrimSpace(k), strings.TrimSpace(v)) // a bad line leaves the default
		}
	}
	return c
}

func (c *config) set(key, value string) error {
	switch key {
	case "ask-above":
		n, err := parseSize(value)
		if err != nil {
			return err
		}
		c.askAbove = n
	case "keep-days":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 3650 {
			return fmt.Errorf(tr("0에서 3650 사이의 숫자를 쓰세요: %s", "use a number from 0 to 3650: %s"), value)
		}
		c.keepDays = n
	case "offer-setup":
		if value != "yes" && value != "no" {
			return fmt.Errorf(tr("yes나 no를 쓰세요: %s", "use yes or no: %s"), value)
		}
		c.offerSetup = value == "yes"
	default:
		return fmt.Errorf(tr("없는 설정입니다: %s (ask-above, keep-days, offer-setup)", "unknown setting: %s (ask-above, keep-days, offer-setup)"), key)
	}
	return nil
}

var sizeForm = regexp.MustCompile(`(?i)^(\d{1,16}(?:\.\d{1,3})?)\s*([KMGT]?)B?$`)

func parseSize(s string) (int64, error) {
	bad := fmt.Errorf(tr("크기는 5GB나 500MB처럼 쓰세요: %s", "write a size like 5GB or 500MB: %s"), s)
	m := sizeForm.FindStringSubmatch(s)
	if m == nil {
		return 0, bad
	}
	unit := 0
	if m[2] != "" {
		unit = strings.Index("KMGT", strings.ToUpper(m[2])) + 1
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if f *= float64(int64(1) << (10 * unit)); err != nil || f > 1<<60 {
		return 0, bad
	}
	return int64(f), nil
}

// configCommand shows the settings, or changes one.
func configCommand(args []string) int {
	p, err := configPath()
	if err != nil {
		return fail(err)
	}
	c := loadConfig()
	offer := func() string {
		if c.offerSetup {
			return "yes"
		}
		return "no"
	}
	if len(args) == 2 {
		if err := c.set(args[0], args[1]); err != nil {
			return fail(err)
		}
		err := os.MkdirAll(filepath.Dir(p), 0o700)
		if err == nil {
			err = os.WriteFile(p, []byte(fmt.Sprintf("ask-above=%dB\nkeep-days=%d\noffer-setup=%s\n", c.askAbove, c.keepDays, offer())), 0o600)
		}
		if err != nil {
			return fail(err)
		}
	} else if len(args) != 0 {
		return fail("usage: sshdrop config [ask-above 5GB | keep-days 30 | offer-setup no]")
	}
	ask, keep := sizeText(c.askAbove), fmt.Sprintf(tr("%d일", "%d days"), c.keepDays)
	if c.askAbove == 0 {
		ask = tr("묻지 않음", "never")
	}
	if c.keepDays == 0 {
		keep = tr("지우지 않음", "never deleted")
	}
	fmt.Printf("ask-above  %-14s %s\n", ask, tr("이보다 크면 보내기 전에 확인 (0: 묻지 않음)", "ask before sending more than this (0: never)"))
	fmt.Printf("keep-days  %-14s %s\n", keep, tr("보낸 파일을 서버에 보관하는 기간 (0: 지우지 않음)", "how long sent files stay on the server (0: for good)"))
	fmt.Printf("offer-setup %-13s %s\n", offer(), tr("키가 없는 서버에 접속할 때 등록할지 묻기 (yes, no)", "ask to add your key when a server does not have it (yes, no)"))
	fmt.Println(p)
	return 0
}
