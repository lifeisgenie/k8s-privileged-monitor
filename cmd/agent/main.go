package main

import (
 "context"
 "log"
 "net/http"
 "os"
 "time"

 "k8s-privileged-monitor/pkg/agg"
 "k8s-privileged-monitor/pkg/api"
 "k8s-privileged-monitor/pkg/indexer"
 "k8s-privileged-monitor/pkg/sampler"
)

func main() {
 node := os.Getenv("NODE_NAME")
 if node == "" {
   if hn, err := os.Hostname(); err == nil {
    node = hn
   }
 }

 ctx := context.Background()
 ix, err := indexer.New(ctx)
 if err != nil {
   log.Fatalf("indexer init: %v", err)
 }

 store := agg.NewStore(300) // 최근 300초 보관
 s := sampler.New(node, ix, store)

 // 1초 주기로 수집
 go func() {
   t := time.NewTicker(1 * time.Second)
   defer t.Stop()
   for range t.C {
    s.Tick()
   }
 }()

 // REST API 서버
 mux := http.NewServeMux()
 api.New(store, ix, node).Register(mux)

 addr := ":8080"
 log.Printf("k8s-privileged-monitor up on %s (node=%s) %s", addr, node, ix.String())
 log.Fatal(http.ListenAndServe(addr, mux))
}
