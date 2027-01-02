// netcard-echo is a tiny test server for the network card's local datapath test: it answers
// HTTP on the given TCP port with its own name and echoes UDP datagrams.
//
//	netcard-echo NAME PORT
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: netcard-echo NAME PORT")
		os.Exit(2)
	}
	name, port := os.Args[1], os.Args[2]
	go func() {
		pc, err := net.ListenPacket("udp4", ":"+port)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return
		}
		buf := make([]byte, 1500)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(append([]byte(name+": "), buf[:n]...), a)
		}
	}()
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s (client %s)\n", name, r.RemoteAddr)
	})
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
