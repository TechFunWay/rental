package server

import (
	"net"
	"sort"
)

// defaultTCPListenHosts 返回默认直连端口允许监听的 IPv4 地址：本机回环
// 127.0.0.1 + 各网卡上的局域网 IPv4（RFC1918 私有地址、链路本地地址、
// 100.64.0.0/10 运营商级共享地址）。
//
// 飞牛应用中心审核指出：net.Listen("tcp", ":端口") 在 Linux 上会绑到 IPv6
// 全地址 [::]:端口（双栈），设备带公网 IPv6 时端口直接暴露。所以默认不用
// 通配地址、也不监听任何 IPv6 地址，只绑上述具体地址；需要放宽范围时由
// 调用方通过 -host 显式指定；其中 0.0.0.0 不走这条受限路径，按原来的
// net.Listen("tcp", "0.0.0.0:端口") 双栈监听（含 IPv6，公网可达）。
func defaultTCPListenHosts() []string {
	hosts := []string{"127.0.0.1"}
	seen := map[string]bool{"127.0.0.1": true}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return hosts
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipnet.IP.To4()
		if ip4 == nil || !isLANIPv4(ip4) {
			continue
		}
		s := ip4.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		hosts = append(hosts, s)
	}
	sort.Strings(hosts[1:])
	return hosts
}

// isLANIPv4 判断一个 IPv4 地址是否属于对局域网可见的范围：回环、私有地址、
// 链路本地地址与 100.64.0.0/10（运营商级 NAT 共享地址）。公网 IPv4 不算，
// 避免把直连端口暴露到公网地址上。
func isLANIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsLinkLocalUnicast() {
		return true
	}
	return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}
