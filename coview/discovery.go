package main

import (
	"encoding/json"
	"net"
	"os/exec"
	"sort"
	"time"
)

// Room discovery: a joiner sends discoverProbe over UDP to RoomPort on every LAN broadcast
// address, every online Tailscale peer (Tailscale carries no broadcast) and this PC; an
// owner's CoView answers with a roomBeacon. The passcode is never part of the answer.
const discoverProbe = "COVIEW?1"

type roomBeacon struct {
	ID      string `json:"id"` // owner identity, to merge answers that came over several networks
	Name    string `json:"name"`
	Owner   string `json:"owner"`
	Members int    `json:"members"`
	// Avatar is the hash of the owner's avatar, which GET /owner-avatar serves; "" for none, or
	// from CoView 0.3.0 and before.
	Avatar string `json:"avatar,omitempty"`
}

// FoundRoom is one room the lobby can offer to join.
type FoundRoom struct {
	roomBeacon
	Addr string `json:"addr"`
	Via  string `json:"via"` // 本机, 局域网 or Tailscale
}

// serveDiscovery answers probes until conn is closed.
func serveDiscovery(conn net.PacketConn, beacon func() roomBeacon) {
	buf := make([]byte, 64)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		if string(buf[:n]) == discoverProbe {
			b, _ := json.Marshal(beacon())
			conn.WriteTo(b, from)
		}
	}
}

// discoverRooms probes for open rooms and collects answers for wait.
func discoverRooms(wait time.Duration) []FoundRoom {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil
	}
	defer conn.Close()
	targets := append(append(broadcastAddrs(), net.IPv4(127, 0, 0, 1)), tailscalePeers()...)
	for _, ip := range targets {
		conn.WriteTo([]byte(discoverProbe), &net.UDPAddr{IP: ip, Port: RoomPort})
	}

	byID := map[string]FoundRoom{}
	buf := make([]byte, 2048)
	conn.SetReadDeadline(time.Now().Add(wait))
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		var r FoundRoom
		if json.Unmarshal(buf[:n], &r.roomBeacon) != nil || r.ID == "" {
			continue
		}
		r.Addr, r.Via = from.IP.String(), networkOf(from.IP)
		// The same room answers once per network; offer the most direct one.
		if old, ok := byID[r.ID]; !ok || viaRank[r.Via] < viaRank[old.Via] {
			byID[r.ID] = r
		}
	}
	rooms := make([]FoundRoom, 0, len(byID))
	for _, r := range byID {
		rooms = append(rooms, r)
	}
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].Name < rooms[j].Name })
	return rooms
}

var viaRank = map[string]int{"本机": 0, "局域网": 1, "Tailscale": 2}

var tailnet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func networkOf(ip net.IP) string {
	switch {
	case ip.IsLoopback():
		return "本机"
	case tailnet.Contains(ip):
		return "Tailscale"
	}
	return "局域网"
}

// broadcastAddrs lists the directed broadcast address of every IPv4 LAN this PC is on
// (Windows sends 255.255.255.255 out of one interface only).
func broadcastAddrs() []net.IP {
	var out []net.IP
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := n.IP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || tailnet.Contains(ip4) {
			continue
		}
		b := make(net.IP, 4)
		for i := range b {
			b[i] = ip4[i] | ^n.Mask[len(n.Mask)-4+i]
		}
		out = append(out, b)
	}
	return out
}

// tailscalePeers lists the IPv4 addresses of online Tailscale peers, if Tailscale is installed.
func tailscalePeers() []net.IP {
	bin, err := exec.LookPath("tailscale")
	if err != nil {
		bin = `C:\Program Files\Tailscale\tailscale.exe`
	}
	cmd := exec.Command(bin, "status", "--json")
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var st struct {
		Peer map[string]struct {
			Online       bool
			TailscaleIPs []string
		}
	}
	json.Unmarshal(out, &st)
	var ips []net.IP
	for _, p := range st.Peer {
		for _, s := range p.TailscaleIPs {
			if ip := net.ParseIP(s); p.Online && ip.To4() != nil {
				ips = append(ips, ip)
			}
		}
	}
	return ips
}
