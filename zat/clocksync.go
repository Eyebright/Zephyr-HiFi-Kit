// Package zat defines the ZAT wire protocol.
package zat

import (
	"encoding/binary"
	"errors"
)

// ClockSync packet format (UDP, 32 bytes fixed):
//
//	[0:4]   seq           uint32  — matches PING to PONG
//	[4:12]  serverSendNs  int64   — server's monotonic clock when PING was sent
//	[12:20] agentRecvNs   int64   — agent's monotonic clock when PING was received
//	[20:28] agentSendNs   int64   — agent's monotonic clock when PONG was sent
//	[28:32] reserved      uint32  — future use, must be zero
const ClockSyncPacketSize = 32

// ClockSyncPing builds a PING packet with the given sequence and server send time.
func ClockSyncPing(seq uint32, serverSendNs int64) []byte {
	buf := make([]byte, ClockSyncPacketSize)
	binary.BigEndian.PutUint32(buf[0:4], seq)
	binary.BigEndian.PutUint64(buf[4:12], uint64(serverSendNs))
	// agentRecvNs and agentSendNs are zero (agent fills them in)
	return buf
}

// ClockSyncPong builds a PONG packet echoing the PING's seq and serverSendNs,
// plus the agent's receive and send times.
func ClockSyncPong(seq uint32, serverSendNs, agentRecvNs, agentSendNs int64) []byte {
	buf := make([]byte, ClockSyncPacketSize)
	binary.BigEndian.PutUint32(buf[0:4], seq)
	binary.BigEndian.PutUint64(buf[4:12], uint64(serverSendNs))
	binary.BigEndian.PutUint64(buf[12:20], uint64(agentRecvNs))
	binary.BigEndian.PutUint64(buf[20:28], uint64(agentSendNs))
	return buf
}

// ParseClockSync parses a clock sync packet. Returns seq, serverSendNs, agentRecvNs, agentSendNs.
func ParseClockSync(data []byte) (seq uint32, serverSendNs, agentRecvNs, agentSendNs int64, err error) {
	if len(data) != ClockSyncPacketSize {
		return 0, 0, 0, 0, errors.New("clock sync packet wrong size")
	}
	seq = binary.BigEndian.Uint32(data[0:4])
	serverSendNs = int64(binary.BigEndian.Uint64(data[4:12]))
	agentRecvNs = int64(binary.BigEndian.Uint64(data[12:20]))
	agentSendNs = int64(binary.BigEndian.Uint64(data[20:28]))
	return
}
