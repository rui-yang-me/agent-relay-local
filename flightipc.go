package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Join a live discovery/quota call only. No on-disk response, TTL or inference replay.
func livePreflight(ctx context.Context, key string, run func(context.Context) ([]byte, error)) ([]byte, error) {
	if key != "models" && key != "usage\x00--json" {
		return run(ctx)
	}
	home, err := queueHomeDir()
	if err != nil {
		return run(ctx)
	}
	fi, err := os.Lstat(home)
	if err != nil || fi.Mode().Perm()&0077 != 0 {
		return run(ctx)
	}
	env := os.Environ()
	sort.Strings(env)
	h := sha256.New()
	fmt.Fprintln(h, key)
	for _, v := range env {
		if !strings.HasPrefix(v, "PWD=") && !strings.HasPrefix(v, "OLDPWD=") && !strings.HasPrefix(v, "_=") {
			h.Write([]byte(v + "\x00"))
		}
	}
	path := filepath.Join(home, fmt.Sprintf("q-%x.sock", h.Sum(nil)[:12]))
	if len(path) > 100 {
		return run(ctx)
	}
	ln, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		c, e := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
		if e != nil {
			return run(ctx)
		}
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		c.SetReadDeadline(time.Now().Add(2 * time.Minute))
		var n uint32
		if binary.Read(c, binary.BigEndian, &n) != nil || n == 0 || n > providerMaxQueryOutput {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("shared preflight unavailable")
		}
		out := make([]byte, n)
		if _, err := io.ReadFull(c, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	defer ln.Close()
	clients := make(chan []net.Conn, 1)
	go func() {
		var list []net.Conn
		for {
			c, e := ln.Accept()
			if e != nil {
				break
			}
			if len(list) < 32 {
				list = append(list, c)
			} else {
				c.Close()
			}
		}
		clients <- list
	}()
	data, err := run(ctx)
	ln.Close()
	deadline := time.Now().Add(time.Second)
	for _, c := range <-clients {
		if err == nil && len(data) <= providerMaxQueryOutput {
			c.SetWriteDeadline(deadline)
			if binary.Write(c, binary.BigEndian, uint32(len(data))) == nil {
				_, _ = c.Write(data)
			}
		}
		c.Close()
	}
	return data, err
}
