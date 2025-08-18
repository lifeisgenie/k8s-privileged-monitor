package cgroup

import (
    "bufio"
    "errors"
    "io"
    "os"
    "path/filepath"
    "regexp"
    "strconv"
    "strings"
)

func readUint64File(p string) (uint64, error) {
    b, err := os.ReadFile(p)
    if err != nil { return 0, err }
    s := strings.TrimSpace(string(b))
    v, err := strconv.ParseUint(s, 10, 64)
    if err != nil { return 0, err }
    return v, nil
}

// CPU
func ReadCPUUsageV2(cgPath string) (uint64 /*usec*/, error) {
    statPath := filepath.Join(cgPath, "cpu.stat")
    f, err := os.Open(statPath)
    if err != nil { return 0, err }
    defer f.Close()
    rd := bufio.NewReader(f)
    for {
        line, err := rd.ReadString('\n')
        if strings.HasPrefix(line, "usage_usec ") {
            fields := strings.Fields(line)
            if len(fields) == 2 {
                v, _ := strconv.ParseUint(fields[1], 10, 64)
                return v, nil
            }
        }
        if err != nil {
            if errors.Is(err, io.EOF) { break }
            return 0, err
        }
    }
    return 0, errors.New("usage_usec not found")
}

func ReadCPUUsageV1(cgPath string) (uint64 /*ns*/, error) {
    return readUint64File(filepath.Join(cgPath, "cpuacct.usage"))
}

// Memory
func ReadMemCurrentV2(cgPath string) (uint64, error) {
    return readUint64File(filepath.Join(cgPath, "memory.current"))
}
func ReadMemCurrentV1(cgPath string) (uint64, error) {
    return readUint64File(filepath.Join(cgPath, "memory.usage_in_bytes"))
}

// Disk I/O
var reKV = regexp.MustCompile(`(\w+)=([0-9]+)`)

func ReadIOBytesV2(cgPath string) (rbytes, wbytes uint64, _ error) {
    f, err := os.Open(filepath.Join(cgPath, "io.stat"))
    if err != nil { return 0,0, err }
    defer f.Close()
    rd := bufio.NewReader(f)
    for {
        line, err := rd.ReadString('\n')
        if len(line) > 0 {
            m := reKV.FindAllStringSubmatch(line, -1)
            var lr, lw uint64
            for _, kv := range m {
                if len(kv) != 3 { continue }
                key := kv[1]
                val, _ := strconv.ParseUint(kv[2], 10, 64)
                switch key {
                case "rbytes": lr += val
                case "wbytes": lw += val
                }
            }
            rbytes += lr; wbytes += lw
        }
        if err != nil {
            if errors.Is(err, io.EOF) { break }
            return 0,0, err
        }
    }
    return
}

func ReadIOBytesV1(cgPath string) (rbytes, wbytes uint64, _ error) {
    f, err := os.Open(filepath.Join(cgPath, "blkio.throttle.io_service_bytes"))
    if err != nil { return 0,0, err }
    defer f.Close()
    rd := bufio.NewReader(f)
    for {
        line, err := rd.ReadString('\n')
        if len(line) > 0 {
            fields := strings.Fields(line)
            if len(fields) == 3 {
                op := fields[1]
                val, _ := strconv.ParseUint(fields[2], 10, 64)
                if op == "Read" { rbytes += val }
                if op == "Write" { wbytes += val }
            }
        }
        if err != nil {
            if errors.Is(err, io.EOF) { break }
            return 0,0, err
        }
    }
    return
}
