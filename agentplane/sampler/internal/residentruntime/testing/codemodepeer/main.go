// Command codemodepeer stands in for the Code Mode host process in resident-runtime tests. It
// bridges its stdin and stdout to the test's fake peer listening at $CODEMODE_TEST_PEER, so the
// test plays the host's protocol side while the manager supervises a real child process.
package main

import (
	"io"
	"log"
	"net"
	"os"
)

func main() {
	address := os.Getenv("CODEMODE_TEST_PEER")
	if address == "" {
		log.Fatal("CODEMODE_TEST_PEER is not set")
	}
	connection, err := net.Dial("tcp", address)
	if err != nil {
		log.Fatal(err)
	}
	defer connection.Close()
	go func() { _, _ = io.Copy(connection, os.Stdin) }()
	_, _ = io.Copy(os.Stdout, connection)
}
