package netscan

import "strings"

// Protocol identifies a Motty-connectable or well-known remote service protocol
// detected on an open port.
type Protocol uint8

const (
	ProtocolNone Protocol = iota
	ProtocolSSH
	ProtocolRDP
	ProtocolVNC
	ProtocolTelnet
	ProtocolFTP
	ProtocolHTTP
	ProtocolHTTPS
)

// Name returns a short uppercase protocol label, or empty for ProtocolNone.
func (p Protocol) Name() string {
	switch p {
	case ProtocolSSH:
		return "SSH"
	case ProtocolRDP:
		return "RDP"
	case ProtocolVNC:
		return "VNC"
	case ProtocolTelnet:
		return "Telnet"
	case ProtocolFTP:
		return "FTP"
	case ProtocolHTTP:
		return "HTTP"
	case ProtocolHTTPS:
		return "HTTPS"
	default:
		return ""
	}
}

// Connectable reports whether Motty can directly launch a terminal, desktop, or
// file session for this protocol from scan results.
func (p Protocol) Connectable() bool {
	switch p {
	case ProtocolSSH, ProtocolRDP, ProtocolVNC, ProtocolTelnet, ProtocolFTP:
		return true
	default:
		return false
	}
}

// wellKnownServices maps common TCP ports to concise service names for display
// in the port scanner and network scanner.
var wellKnownServices = map[uint16]string{
	20:    "FTP-Data",
	21:    "FTP",
	22:    "SSH",
	23:    "Telnet",
	25:    "SMTP",
	53:    "DNS",
	69:    "TFTP",
	80:    "HTTP",
	88:    "Kerberos",
	110:   "POP3",
	111:   "RPCBind",
	123:   "NTP",
	135:   "MSRPC",
	137:   "NetBIOS-NS",
	138:   "NetBIOS-DGM",
	139:   "NetBIOS-SSN",
	143:   "IMAP",
	161:   "SNMP",
	389:   "LDAP",
	443:   "HTTPS",
	445:   "SMB",
	465:   "SMTPS",
	514:   "Syslog",
	548:   "AFP",
	554:   "RTSP",
	587:   "Submission",
	631:   "IPP",
	636:   "LDAPS",
	873:   "Rsync",
	990:   "FTPS",
	993:   "IMAPS",
	995:   "POP3S",
	1080:  "SOCKS",
	1433:  "MSSQL",
	1521:  "Oracle",
	1723:  "PPTP",
	1883:  "MQTT",
	2022:  "ET",
	2049:  "NFS",
	2181:  "ZooKeeper",
	2222:  "SSH-Alt",
	2375:  "Docker",
	2376:  "Docker-TLS",
	2379:  "etcd",
	3000:  "HTTP-Dev",
	3128:  "Squid",
	3306:  "MySQL",
	3389:  "RDP",
	3690:  "SVN",
	4222:  "NATS",
	4369:  "EPMD",
	5000:  "UPnP / Registry",
	5432:  "PostgreSQL",
	5672:  "AMQP",
	5900:  "VNC",
	5901:  "VNC-1",
	5902:  "VNC-2",
	5903:  "VNC-3",
	5904:  "VNC-4",
	5905:  "VNC-5",
	5984:  "CouchDB",
	5985:  "WinRM-HTTP",
	5986:  "WinRM-HTTPS",
	6000:  "X11",
	6379:  "Redis",
	6443:  "Kubernetes-API",
	7000:  "AirPlay / HTTP",
	7001:  "WebLogic",
	7890:  "Proxy",
	8000:  "HTTP-Alt",
	8006:  "Proxmox",
	8008:  "HTTP-Alt",
	8080:  "HTTP-Alt",
	8081:  "HTTP-Alt",
	8123:  "ClickHouse",
	8200:  "Vault",
	8443:  "HTTPS-Alt",
	8888:  "HTTP-Alt",
	9000:  "Sonar / MinIO",
	9001:  "MinIO-Console",
	9090:  "Prometheus",
	9092:  "Kafka",
	9200:  "Elasticsearch",
	9300:  "Elasticsearch",
	9443:  "HTTPS-Alt",
	10250: "Kubelet",
	11211: "Memcached",
	15672: "RabbitMQ-UI",
	27017: "MongoDB",
	32400: "Plex",
}

// ServiceName returns the common service label for a TCP port, or "" when the
// port is not in the well-known table.
func ServiceName(port uint16) string {
	return wellKnownServices[port]
}

// DetectProtocol infers the remote protocol for an open port using its passive
// server banner first (so SSH on port 2222 or VNC on port 5901 is recognized)
// and falling back to well-known port numbers.
func DetectProtocol(port uint16, banner string) Protocol {
	trimmed := strings.TrimSpace(banner)
	switch {
	case strings.HasPrefix(trimmed, "SSH-"):
		return ProtocolSSH
	case strings.HasPrefix(trimmed, "RFB "):
		return ProtocolVNC
	case strings.HasPrefix(trimmed, "220") && (port == 21 || strings.Contains(strings.ToUpper(trimmed), "FTP")):
		return ProtocolFTP
	}
	switch port {
	case 22:
		return ProtocolSSH
	case 3389:
		return ProtocolRDP
	case 5900, 5901, 5902, 5903, 5904, 5905, 5906, 5907, 5908, 5909:
		return ProtocolVNC
	case 23:
		return ProtocolTelnet
	case 21:
		return ProtocolFTP
	case 80, 8000, 8008, 8080, 8081, 8888:
		return ProtocolHTTP
	case 443, 8443, 9443:
		return ProtocolHTTPS
	}
	return ProtocolNone
}

// ServiceLabel returns the best human-readable service name for an open port,
// preferring banner-confirmed protocols (like SSH on a custom port) over the
// static port table.
func ServiceLabel(port uint16, banner string) string {
	trimmed := strings.TrimSpace(banner)
	if strings.HasPrefix(trimmed, "SSH-") {
		return "SSH"
	}
	if strings.HasPrefix(trimmed, "RFB ") {
		return "VNC"
	}
	if name := ServiceName(port); name != "" {
		return name
	}
	return ""
}
