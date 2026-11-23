// Command graveyard runs four fake legacy services for demos and tests:
//
//	:8001 Crypt Bank          SOAP 1.1 rpc/encoded (multiRef)
//	:8002 Haunted Hotel       SOAP 1.2 document/literal, split WSDL/XSD imports
//	:8003 Graveyard Inventory XML-RPC with introspection
//	:8004 Silent Morgue       XML-RPC without introspection (docs page only)
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"time"
)

func serve(wg *sync.WaitGroup, addr string, mux http.Handler, name string) *http.Server {
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("🪦 %s listening on %s", name, addr)
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Printf("%s: %v", name, err)
		}
	}()
	return srv
}

func main() {
	host := os.Getenv("GRAVEYARD_BIND")
	var wg sync.WaitGroup
	var srvs []*http.Server

	bank := http.NewServeMux()
	bank.HandleFunc("/CryptBank", cryptBankHandler)
	srvs = append(srvs, serve(&wg, host+":8001", bank, "Crypt Bank (SOAP 1.1 rpc/encoded)"))

	hotel := http.NewServeMux()
	hotel.HandleFunc("/HauntedHotel", hotelHandler)
	srvs = append(srvs, serve(&wg, host+":8002", hotel, "Haunted Hotel (SOAP 1.2 doc/literal)"))

	inv := http.NewServeMux()
	inv.HandleFunc("/RPC2", newInventory().handler(""))
	srvs = append(srvs, serve(&wg, host+":8003", inv, "Graveyard Inventory (XML-RPC)"))

	morgue := http.NewServeMux()
	m := newMorgue()
	morgue.HandleFunc("/RPC2", m.handler(morgueDocs))
	morgue.HandleFunc("/docs.html", m.handler(morgueDocs))
	srvs = append(srvs, serve(&wg, host+":8004", morgue, "Silent Morgue (XML-RPC, no introspection)"))

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, s := range srvs {
		_ = s.Shutdown(ctx)
	}
	wg.Wait()
}
