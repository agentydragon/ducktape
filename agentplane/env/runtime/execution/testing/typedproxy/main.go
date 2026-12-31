// typedproxy_bin serves the native executor through the production typed proxy.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/directexecutor"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "explicit insecure loopback gRPC address")

	incarnationUID := flag.String("incarnation-uid", "test-pod-uid", "explicit local-test executor incarnation")
	flag.Parse()
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("--listen must be an IP loopback address")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(listener.Addr().String())
	if err := directexecutor.Serve(ctx, listener, *incarnationUID); err != nil {
		log.Fatal(err)
	}
}
