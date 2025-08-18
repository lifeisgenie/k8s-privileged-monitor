package api

import (
    "encoding/json"
    "net/http"
    "time"

    "k8s-privileged-monitor/pkg/agg"
    "k8s-privileged-monitor/pkg/indexer"
    "k8s-privileged-monitor/pkg/types"
)

type Server struct {
    Store *agg.Store
    IX    *indexer.Indexer
    Node  string
}

func New(store *agg.Store, ix *indexer.Indexer, node string) *Server {
    return &Server{Store: store, IX: ix, Node: node}
}

func (s *Server) Register(mux *http.ServeMux) {
    mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request){ w.WriteHeader(200) })

    // Nodes
    mux.HandleFunc("/api/nodes", s.getNodes)
    mux.HandleFunc("/api/nodes/", s.getNodeDetail) // /api/nodes/{node} or /{node}/pods

    // Pods
    mux.HandleFunc("/api/pods", s.getPods)
    mux.HandleFunc("/api/pods/", s.getPodDetail) // /api/pods/{ns}/{pod}

    // Namespaces + Deployments
    mux.HandleFunc("/api/namespaces", s.getNamespaces)
    mux.HandleFunc("/api/namespaces/", s.nsSubroutes) // /{ns} | /{ns}/pods | /{ns}/deployments | /{ns}/deployments/{dp} | .../pods
}

func writeJSON(w http.ResponseWriter, v any) {
    w.Header().Set("Content-Type", "application/json")
    json.NewEncoder(w).Encode(v)
}

func parseWindow(r *http.Request) time.Duration {
    q := r.URL.Query().Get("window")
    if q == "" { return 0 }
    d, err := time.ParseDuration(q+"s")
    if err != nil { return 0 }
    if d < 0 { return 0 }
    return d
}

func latestOf(store *agg.Store, k types.Key) (types.Metrics, bool) {
    rows := store.Window(k, time.Now().Add(-5*time.Second))
    if len(rows) == 0 { return types.Metrics{}, false }
    return rows[len(rows)-1], true
}

func (s *Server) getNodes(w http.ResponseWriter, r *http.Request) {
    d := parseWindow(r)
    k := types.Key{Kind: types.KindNode, Node: s.Node}
    if d == 0 {
        if m, ok := latestOf(s.Store, k); ok { writeJSON(w, []types.Metrics{m}); return }
        writeJSON(w, []types.Metrics{}); return
    }
    writeJSON(w, s.Store.Window(k, time.Now().Add(-d)))
}

func (s *Server) getNodeDetail(w http.ResponseWriter, r *http.Request) {
    rest := r.URL.Path[len("/api/nodes/"):]
    if rest == "" { w.WriteHeader(404); return }
    parts := split(rest, '/')
    node := parts[0]
    if len(parts) == 1 {
        d := parseWindow(r)
        k := types.Key{Kind: types.KindNode, Node: node}
        if d == 0 {
            if m, ok := latestOf(s.Store, k); ok { writeJSON(w, m); return }
            writeJSON(w, types.Metrics{}); return
        }
        writeJSON(w, s.Store.Window(k, time.Now().Add(-d))); return
    }
    if len(parts) == 2 && parts[1] == "pods" {
        pods := s.IX.ListPodsOnNode(node)
        out := []types.Metrics{}
        for _, p := range pods {
            k := types.Key{Kind: types.KindPod, Node: node, Namespace: p.Namespace, Deployment: p.Deployment, Pod: p.Name}
            if m, ok := latestOf(s.Store, k); ok { out = append(out, m) }
        }
        writeJSON(w, out); return
    }
    w.WriteHeader(404)
}

func (s *Server) getPods(w http.ResponseWriter, r *http.Request) {
    pods := s.IX.ListPodsOnNode(s.Node)
    out := []types.Metrics{}
    for _, p := range pods {
        k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: p.Namespace, Deployment: p.Deployment, Pod: p.Name}
        if m, ok := latestOf(s.Store, k); ok { out = append(out, m) }
    }
    writeJSON(w, out)
}

func (s *Server) getPodDetail(w http.ResponseWriter, r *http.Request) {
    rest := r.URL.Path[len("/api/pods/"):]
    parts := split(rest, '/')

    var ns, pod string
    switch len(parts) {
    case 1: // /api/pods/<pod>
        pod = parts[0]
        matches := []indexer.PodInfo{}
        for _, p := range s.IX.ListPodsOnNode(s.Node) {
            if p.Name == pod {
                matches = append(matches, p)
            }
        }
        if len(matches) == 0 { w.WriteHeader(404); return }
        if len(matches) > 1 { w.WriteHeader(409); writeJSON(w, matches); return }
        ns = matches[0].Namespace
    case 2: // /api/pods/<ns>/<pod>
        ns, pod = parts[0], parts[1]
    default:
        w.WriteHeader(400); return
    }

    d := parseWindow(r)
    k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: ns, Pod: pod, Deployment: s.IX.DeploymentOf(ns, pod)}
    if d == 0 {
        if m, ok := latestOf(s.Store, k); ok { writeJSON(w, m); return }
        writeJSON(w, types.Metrics{}); return
    }
    writeJSON(w, s.Store.Window(k, time.Now().Add(-d)))
}

func (s *Server) getNamespaces(w http.ResponseWriter, r *http.Request) {
    nss, err := s.IX.ListNamespaces()
    if err != nil { w.WriteHeader(500); w.Write([]byte(err.Error())); return }
    out := []types.Metrics{}
    for _, ns := range nss {
        sum := s.aggregateNS(ns)
        out = append(out, sum)
    }
    writeJSON(w, out)
}

func (s *Server) nsSubroutes(w http.ResponseWriter, r *http.Request) {
    rest := r.URL.Path[len("/api/namespaces/"):]
    parts := split(rest, '/')
    if len(parts) == 0 { w.WriteHeader(404); return }
    ns := parts[0]
    if len(parts) == 1 {
        writeJSON(w, s.aggregateNS(ns)); return
    }
    if len(parts) == 2 && parts[1] == "pods" {
        out := []types.Metrics{}
        for _, p := range s.IX.ListPodsOnNode(s.Node) {
            if p.Namespace != ns { continue }
            k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: ns, Deployment: p.Deployment, Pod: p.Name}
            if m, ok := latestOf(s.Store, k); ok { out = append(out, m) }
        }
        writeJSON(w, out); return
    }
    if parts[1] == "deployments" {
        if len(parts) == 2 {
            set := map[string]struct{}{}
            for _, p := range s.IX.ListPodsOnNode(s.Node) {
                if p.Namespace == ns && p.Deployment != "" { set[p.Deployment] = struct{}{} }
            }
            names := []string{}
            for d := range set { names = append(names, d) }
            writeJSON(w, names); return
        }
        if len(parts) == 3 {
            dp := parts[2]
            writeJSON(w, s.aggregateDP(ns, dp)); return
        }
        if len(parts) == 4 && parts[3] == "pods" {
            dp := parts[2]
            out := []types.Metrics{}
            for _, p := range s.IX.ListPodsOnNode(s.Node) {
                if p.Namespace != ns || p.Deployment != dp { continue }
                k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: ns, Deployment: dp, Pod: p.Name}
                if m, ok := latestOf(s.Store, k); ok { out = append(out, m) }
            }
            writeJSON(w, out); return
        }
    }
    w.WriteHeader(404)
}

func (s *Server) aggregateNS(ns string) types.Metrics {
    sum := types.Metrics{Timestamp: time.Now().UTC(), Namespace: ns}
    for _, p := range s.IX.ListPodsOnNode(s.Node) {
        if p.Namespace != ns { continue }
        k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: ns, Deployment: p.Deployment, Pod: p.Name}
        if m, ok := latestOf(s.Store, k); ok {
            sum.CPUMillicores += m.CPUMillicores
            sum.MemoryBytes   += m.MemoryBytes
            sum.DiskReadBytes += m.DiskReadBytes
            sum.DiskWriteBytes += m.DiskWriteBytes
            sum.NetworkRxBytes += m.NetworkRxBytes
            sum.NetworkTxBytes += m.NetworkTxBytes
        }
    }
    return sum
}

func (s *Server) aggregateDP(ns, dp string) types.Metrics {
    sum := types.Metrics{Timestamp: time.Now().UTC(), Namespace: ns, Deployment: dp}
    for _, p := range s.IX.ListPodsOnNode(s.Node) {
        if p.Namespace != ns || p.Deployment != dp { continue }
        k := types.Key{Kind: types.KindPod, Node: s.Node, Namespace: ns, Deployment: dp, Pod: p.Name}
        if m, ok := latestOf(s.Store, k); ok {
            sum.CPUMillicores += m.CPUMillicores
            sum.MemoryBytes   += m.MemoryBytes
            sum.DiskReadBytes += m.DiskReadBytes
            sum.DiskWriteBytes += m.DiskWriteBytes
            sum.NetworkRxBytes += m.NetworkRxBytes
            sum.NetworkTxBytes += m.NetworkTxBytes
        }
    }
    return sum
}

func split(s string, sep byte) []string {
    out := []string{}
    cur := ""
    for i:=0; i<len(s); i++ {
        if s[i] == sep {
            if cur != "" { out = append(out, cur); cur = "" }
        } else { cur += string(s[i]) }
    }
    if cur != "" { out = append(out, cur) }
    return out
}
