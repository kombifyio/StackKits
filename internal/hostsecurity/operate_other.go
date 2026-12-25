//go:build !linux

package hostsecurity

func requestOperate(operateRequest) int { return 1 }

func serveOperate() int { return 1 }
