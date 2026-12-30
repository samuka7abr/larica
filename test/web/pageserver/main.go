// Command pageserver serves the tracking page for the tests in test/web, with
// the headers that the realtime service sends. The tests fake the streams.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/samuka7abr/larica/internal/realtime/adapters/httpapi"
)

func main() {
	address := flag.String("addr", "127.0.0.1:4173", "where to listen")
	tiles := flag.String("tiles", "", "URL of the map tiles")
	api := flag.String("api", "", "URL of the Order and Restaurant APIs")
	flag.Parse()
	page, err := httpapi.Page(*tiles, httpapi.WithAPIs(httpapi.APIs{Order: *api, Restaurant: *api}))
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: *address, Handler: page, ReadHeaderTimeout: time.Second}
	log.Fatal(server.ListenAndServe())
}
