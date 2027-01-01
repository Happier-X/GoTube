package tvbox

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Verify the peer of this exact connected socket before writing the first
// HTTP byte. A port number alone doesn't identify the authorized JVM.
func engineConnection(conn net.Conn, pid int) bool {
	local := conn.LocalAddr().(*net.TCPAddr)
	peer := conn.RemoteAddr().(*net.TCPAddr)
	if !local.IP.IsLoopback() || !peer.IP.IsLoopback() || pid <= 0 {
		return false
	}
	const ownerPIDConnections = 4 // TCP_TABLE_OWNER_PID_CONNECTIONS
	var size uint32 = 4096
	for range 3 {
		if size < 4 || size > 16<<20 {
			return false
		}
		buf := make([]byte, size)
		result, _, _ := getTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, ownerPIDConnections, 0)
		if result == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if result != 0 {
			return false
		}
		// MIB_TCPTABLE_OWNER_PID is a DWORD count followed by six-DWORD rows.
		count := binary.LittleEndian.Uint32(buf)
		if count > uint32((len(buf)-4)/24) {
			return false
		}
		for i := range int(count) {
			row := buf[4+i*24:]
			if binary.LittleEndian.Uint32(row) == 5 && int(binary.LittleEndian.Uint32(row[20:])) == pid &&
				int(binary.BigEndian.Uint16(row[8:])) == peer.Port && int(binary.BigEndian.Uint16(row[16:])) == local.Port &&
				peer.IP.Equal(net.IP(row[4:8])) && local.IP.Equal(net.IP(row[12:16])) {
				return true
			}
		}
		return false
	}
	return false
}

func engineControlHTTP(pid int) *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
			if err != nil {
				return nil, err
			}
			if !engineConnection(conn, pid) {
				conn.Close()
				return nil, errEnvelope
			}
			return conn, nil
		},
	}}
}
