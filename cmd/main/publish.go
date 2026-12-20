package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/term"
	"gorgeous-installer/internal/publisheraccess"
	"gorgeous-installer/internal/publishing"
	"os"
	"os/signal"
	"strings"
)

func readArchivePassword(stdin bool) (string, error) {
	fd := int(os.Stdin.Fd())
	if stdin {
		if term.IsTerminal(fd) {
			return "", errors.New("--password-stdin accepts redirected input only")
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("could not read archive password")
		}
		return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
	}
	if !term.IsTerminal(fd) {
		return "", errors.New("use an interactive terminal or pipe a secret via --password-stdin")
	}
	read := func(msg string) (string, error) {
		fmt.Fprint(os.Stderr, msg)
		bytes, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(bytes), err
	}
	a, err := read("Plugin ZIP password: ")
	if err != nil {
		return "", err
	}
	b, err := read("Confirm password: ")
	if err != nil {
		return "", err
	}
	if a != b || strings.TrimSpace(a) == "" {
		return "", errors.New("enter matching nonempty passwords")
	}
	return a, nil
}
func publish(args []string) int {
	return runPublish(args, publisheraccess.Ready)
}

func runPublish(args []string, ready func() bool) int {
	locked := func() int {
		fmt.Fprintln(os.Stderr, "Publisher locked. Enable developer mode and connect the configured publisher YubiKey.")
		return 1
	}
	if !ready() {
		return locked()
	}
	f := flag.NewFlagSet("publish", flag.ContinueOnError)
	file := f.String("config", publishing.Discover(), "GorgeousPublish.json path")
	build := f.Bool("build", false, "run the displayed local build (trusted profiles only)")
	platforms := f.String("platforms", "", "Windows,Linux or a single platform")
	first := f.String("first", "", "first UE version, e.g. 5.0")
	last := f.String("last", "", "last UE version, inclusive")
	skip := f.Bool("skip-plugin", false, "only build demos and examples")
	only := f.Bool("plugin-only", false, "only build encrypted plugin archives")
	item := f.String("item", "", "only build the named demo or example")
	stdin := f.Bool("password-stdin", false, "read the plugin password from redirected stdin instead of a terminal")
	if err := f.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(os.Stderr, err); return 1 }
	if f.NArg() != 0 || *file == "" || *only && (*skip || *item != "") {
		f.Usage()
		return 2
	}
	c, err := publishing.Load(*file)
	if err != nil {
		return fail(err)
	}
	if *platforms != "" {
		c.Platforms = strings.Split(*platforms, ",")
		for i := range c.Platforms {
			c.Platforms[i] = strings.TrimSpace(c.Platforms[i])
		}
	}
	if *first != "" {
		c.First = *first
	}
	if *last != "" {
		c.Last = *last
	}
	if *skip || *item != "" {
		c.SkipPlugin = true
	}
	if *only {
		c.Items = nil
		c.SkipPlugin = false
	}
	if *item != "" {
		for i, it := range c.Items {
			c.Items[i].Disabled = !strings.EqualFold(it.Name, *item)
		}
	}
	if *stdin && (c.SkipPlugin || !*build) {
		return fail(errors.New("--password-stdin requires a plugin build"))
	}
	lines, err := publishing.Plan(*file, c)
	for _, line := range lines {
		fmt.Println(line)
	}
	if err != nil {
		return fail(err)
	}
	if !*build {
		fmt.Println("Preflight only. Use --build to run the selected jobs.")
		return 0
	}
	var password string
	if !c.SkipPlugin {
		password, err = readArchivePassword(*stdin)
		if err != nil {
			return fail(err)
		}
	}
	if !ready() {
		return locked()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err = publishing.Run(ctx, *file, c, password, func(s string) { fmt.Println(s) }); err != nil {
		return fail(err)
	}
	return 0
}
