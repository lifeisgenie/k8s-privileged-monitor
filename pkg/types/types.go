package types

import "time"

type Metrics struct {
    Timestamp       time.Time `json:"timestamp"`
    Node            string    `json:"node,omitempty"`
    Namespace       string    `json:"namespace,omitempty"`
    Deployment      string    `json:"deployment,omitempty"`
    Pod             string    `json:"pod,omitempty"`
    CPUMillicores   int64     `json:"cpu_millicores"`
    MemoryBytes     uint64    `json:"memory_bytes"`
    DiskReadBytes   uint64    `json:"disk_read_bytes"`
    DiskWriteBytes  uint64    `json:"disk_write_bytes"`
    NetworkRxBytes  uint64    `json:"network_rx_bytes"`
    NetworkTxBytes  uint64    `json:"network_tx_bytes"`
}

type Kind string

const (
    KindNode       Kind = "node"
    KindPod        Kind = "pod"
    KindNamespace  Kind = "namespace"
    KindDeployment Kind = "deployment"
)

type Key struct {
    Kind       Kind
    Node       string
    Namespace  string
    Deployment string
    Pod        string
}
