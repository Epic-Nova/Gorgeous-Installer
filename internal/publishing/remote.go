package publishing

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"gorgeous-installer/internal/processcontrol"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

//go:embed remote_build.py
var remoteWorker []byte

var hostPattern = regexp.MustCompile("^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")

func sshAddress(s string) (string, string, error) {
	host, port, hasPort := strings.Cut(s, ":")
	if !hostPattern.MatchString(host) || strings.Contains(host, "..") || len(host) > 320 {
		return "", "", fmt.Errorf("use an SSH alias or user@hostname, optionally followed by :port")
	}
	if hasPort {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return "", "", fmt.Errorf("invalid SSH port")
		}
	}
	return host, port, nil
}

func remoteCheck(c Config, v, p, address string) PlatformCheck {
	r := PlatformCheck{Version: v, Remote: address}
	if _, _, e := sshAddress(address); e != nil {
		r.Detail = e.Error()
		return r
	}
	if p == "Windows" {
		r.Detail = "Windows targets require a local Windows host"
		return r
	}
	parent := platformValue(c.RemoteEngineRoots, p, v)
	if parent != "" && (!path.IsAbs(parent) || path.Clean(parent) != strings.TrimRight(parent, "/") || strings.ContainsAny(parent, "\\\r\n\x00")) {
		r.Detail = "Use an absolute POSIX path for the remote engine parent"
		return r
	}
	if platformValue(c.SDKPaths, p, v) != "" {
		r.Detail = "A remote plugin uses the host SDK. Remove the local SDK override or use a local target."
		return r
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		r.Detail = "Install the OpenSSH client"
		return r
	}
	if parent == "" {
		parent = "host default"
	}
	r.Ready = true
	r.Detail = fmt.Sprintf("SSH %s · %s · sends plugin source on build · Python 3, UE and SDK checked on host during build", address, parent)
	return r
}

type remoteRequest struct {
	Plugin   string `json:"plugin"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	Root     string `json:"root"`
}

// Only the bundled worker appears in the remote command. Profile values travel
// as JSON on stdin followed by the plugin snapshot. ZIP passwords stay local.
func remoteArgs(address string) ([]string, error) {
	host, port, err := sshAddress(address)
	if err != nil {
		return nil, err
	}
	args := []string{"-T", "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=15"}
	if port != "" {
		args = append(args, "-p", port)
	}
	cmd := "python3 -c \"import base64;exec(base64.b64decode('" + base64.StdEncoding.EncodeToString(remoteWorker) + "'))\""
	return append(args, "--", host, cmd), nil
}

func (b *builder) remotePlugin(ctx context.Context, v, p, plugin, archive, dir string) (string, error) {
	address := platformValue(b.RemoteTargets, p, v)
	args, err := remoteArgs(address)
	if err != nil {
		return "", err
	}
	header, err := json.Marshal(remoteRequest{plugin, UnrealPlatform(p), v, platformValue(b.RemoteEngineRoots, p, v)})
	if err != nil {
		return "", err
	}
	input, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer input.Close()
	output, err := os.CreateTemp(dir, "reply-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(output.Name())
	b.log(fmt.Sprintf("Sending %s source to %s for %s · UE %s", plugin, address, p, v))
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin = io.MultiReader(bytes.NewReader(append(header, '\n')), input)
	cmd.Stdout = output
	cmd.Stderr = &progressWriter{b.log}
	if err = processcontrol.Start(cmd); err == nil {
		err = processcontrol.Wait(cmd)
	}
	closeErr := output.Close()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("remote BuildPlugin on %s failed: %w", address, err)
	}
	if closeErr != nil {
		return "", closeErr
	}
	dst := filepath.Join(dir, "Remote-"+p)
	if err = unpackReply(ctx, output.Name(), dst); err != nil {
		return "", fmt.Errorf("invalid %s package from %s: %w", p, address, err)
	}
	return dst, nil
}

func unpackReply(ctx context.Context, file, dst string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	if err = os.Mkdir(dst, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()
	var used uint64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !fs.ValidPath(f.Name) || f.Name == "." || !filepath.IsLocal(f.Name) || !f.Mode().IsRegular() || strings.ContainsAny(f.Name, "\\:\x00\r\n") {
			return fmt.Errorf("unsafe remote member %q", f.Name)
		}
		if f.UncompressedSize64 > (32<<30)-used {
			return fmt.Errorf("remote package exceeds 32 GiB")
		}
		used += f.UncompressedSize64
		local := filepath.FromSlash(f.Name)
		if err := root.MkdirAll(filepath.Dir(local), 0700); err != nil {
			return err
		}
		target, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|f.Mode().Perm()&0100)
		if err != nil {
			return err
		}
		rc, err := f.Open()
		if err == nil {
			_, err = io.Copy(target, rc)
			rc.Close()
		}
		ce := target.Close()
		if err != nil {
			return err
		}
		if ce != nil {
			return ce
		}
	}
	return nil
}
