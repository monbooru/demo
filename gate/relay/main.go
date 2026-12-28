package main

import (
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"syscall"
)

func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: relay <socket> <monbooru config> <monloader config>")
	}
	sock, mbConf, mlConf := os.Args[1], os.Args[2], os.Args[3]
	done := make(chan string, 2)
	for _, app := range [][]string{{"/app/monloader", "-desktop=false", "-config", mlConf}, {"/app/monbooru", "-desktop=false", "-config", mbConf}} {
		cmd := exec.Command(app[0], app[1:]...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		if err := cmd.Start(); err != nil {
			log.Fatal(err)
		}
		go func(name string) {
			_ = cmd.Wait()
			done <- name
		}(app[0])
	}
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.Chmod(sock, 0o660); err != nil {
		log.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go relay(c)
		}
	}()
	log.Fatalf("%s stopped", <-done)
}

func relay(a net.Conn) {
	defer a.Close()
	b, err := net.Dial("tcp", "127.0.0.1:8455")
	if err != nil {
		return
	}
	defer b.Close()
	go func() {
		_, _ = io.Copy(b, a)
		if t, ok := b.(*net.TCPConn); ok {
			_ = t.CloseWrite()
		}
	}()
	_, _ = io.Copy(a, b)
}
