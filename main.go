package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

var version = "dev"

func newUUID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		now := time.Now().UnixNano()
		for index := range value {
			value[index] = byte(now >> (index * 3))
		}
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

func publicPort() string {
	port := strings.TrimSpace(os.Getenv("WENDAO_PORT"))
	if port == "" {
		return "8787"
	}
	return port
}

func authPageURL() string {
	return "http://127.0.0.1:" + publicPort() + "/auth"
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	manager := newAuthManager()
	defer manager.close()
	if manualCookieHeader() == "" {
		manager.initialize()
	}
	gateway := &gateway{auth: manager}
	host := strings.TrimSpace(os.Getenv("WENDAO_HOST"))
	if host == "" {
		host = "127.0.0.1"
	}
	address := host + ":" + publicPort()
	server := &http.Server{
		Addr:              address,
		Handler:           gateway.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	logStartup(address)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
