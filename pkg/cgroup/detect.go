package cgroup

import "os"

type Version int

const (
    V1 Version = 1
    V2 Version = 2
)

func Detect() Version {
    if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
        return V2
    }
    return V1
}
