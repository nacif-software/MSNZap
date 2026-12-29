//go:build darwin || linux

package main

import (
	"bufio"
	"io"
	"log"
	"net"
	"net/http"
)

// macOS lets only administrators listen on ports 80 and 443, where Messenger
// expects its servers. Its web requests therefore go through this proxy, which
// reaches nothing but the bridge. Wine's settings name the address (msnzap.reg).
const proxyAddr = "127.0.0.1:18888"

var proxyRoutes = map[string]string{
	"127.0.0.1:80":  httpAddr,
	"127.0.0.1:443": webAddr,
	webAddr:         webAddr, // the bridge names its services with this address
}

func listenProxy() (net.Listener, error) {
	l, err := net.Listen("tcp4", proxyAddr)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go proxy(c)
		}
	}()
	return l, nil
}

func proxy(client net.Conn) {
	defer client.Close()
	in := bufio.NewReader(client)
	request, err := http.ReadRequest(in)
	if err != nil {
		return
	}
	host := request.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "80")
	}
	route, ok := proxyRoutes[host]
	if !ok {
		log.Printf("proxy: refused %s", host)
		io.WriteString(client, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	server, err := net.Dial("tcp4", route)
	if err != nil {
		io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	defer server.Close()
	if request.Method == http.MethodConnect {
		io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
		go func() {
			io.Copy(server, in)
			server.(*net.TCPConn).CloseWrite()
		}()
	} else {
		request.Close = true // one request per connection
		request.Header.Del("Proxy-Connection")
		if request.Write(server) != nil {
			return
		}
	}
	io.Copy(client, server)
}
