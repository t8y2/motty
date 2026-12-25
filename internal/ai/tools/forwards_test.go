package tools

import (
	"encoding/json"
	"testing"

	"motty/internal/portforward"
)

// The port forward tools belong only to the desktop HTTP server and to the
// window-free server that asks for them with full access; the in-app catalog
// must not carry them.
func TestForwardToolsAreOfferedOnlyWhereAsked(t *testing.T) {
	if specNamed(Headless(HeadlessOptions{}), NameForwardList) || specNamed(Headless(HeadlessOptions{Commands: true, Hosts: true}), NameForwardUpdate) {
		t.Fatal("port forward tools offered without Forwards")
	}
	offered := Headless(HeadlessOptions{Forwards: true})
	for _, name := range []string{NameForwardList, NameForwardUpdate, NameForwardCreate, NameForwardRemove} {
		if !specNamed(offered, name) {
			t.Fatalf("%s missing from a full-access headless catalog", name)
		}
	}
	specs := ForwardSpecs()
	if len(specs) != 4 {
		t.Fatalf("ForwardSpecs returned %d tools", len(specs))
	}
	for _, spec := range specs {
		full, ok := Lookup(spec.Name)
		if !ok || full.Name != spec.Name || full.Kind != spec.Kind {
			t.Fatalf("%s not found by Lookup or has another kind", spec.Name)
		}
		if len(spec.Description) > 400 {
			t.Errorf("%s description length %d exceeds the headless limit", spec.Name, len(spec.Description))
		}
		if !json.Valid(spec.Schema) {
			t.Errorf("%s schema is not JSON", spec.Name)
		}
	}
	if specNamed(All(), NameForwardUpdate) || specNamed(All(), NameForwardCreate) || specNamed(InApp(), NameForwardUpdate) || specNamed(All(), NameForwardRemove) || specNamed(Targeted(), NameForwardList) {
		t.Fatal("port forward tools leaked into an in-app or window catalog")
	}
}

func TestDecodeForwardListAndUpdate(t *testing.T) {
	if _, err := DecodeForwardList([]byte(`{}`)); err != nil {
		t.Fatalf("empty forward_list arguments were refused: %v", err)
	}
	if _, err := DecodeForwardList([]byte(`{"query":"db"}`)); err == nil {
		t.Fatal("forward_list accepted an unknown field")
	}
	for _, raw := range []string{
		`{"forward_id":3,"destination_host":"10.0.0.7"}`,
		`{"forward_id":3,"destination_host":" db.internal ","destination_port":5433}`,
		`{"forward_id":3,"destination_port":3306}`,
	} {
		if _, err := DecodeForwardUpdate([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	args, err := DecodeForwardUpdate([]byte(`{"forward_id":3,"destination_host":" db.internal "}`))
	if err != nil || args.DestinationHost == nil || *args.DestinationHost != "db.internal" {
		t.Fatalf("host was not trimmed: %+v, %v", args, err)
	}
	for _, raw := range []string{
		`{}`,
		`{"forward_id":0,"destination_host":"10.0.0.7"}`,
		`{"forward_id":3}`,
		`{"forward_id":3,"destination_host":""}`,
		`{"forward_id":3,"destination_host":"10.0.0.7 8"}`,
		`{"forward_id":3,"destination_host":"db\tinternal"}`,
		`{"forward_id":3,"destination_port":0}`,
		`{"forward_id":3,"destination_port":65536}`,
		`{"forward_id":3,"destination_host":"10.0.0.7","other":1}`,
	} {
		if _, err := DecodeForwardUpdate([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestDecodeForwardCreateAndRemove(t *testing.T) {
	args, err := DecodeForwardCreate([]byte(`{"host_id":" host_a ","label":" Database ","local_port":15432,"destination_host":" 10.0.0.5 ","destination_port":5432,"bind_address":" 0.0.0.0 ","auto_start":true,"resume":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if args.HostID != "host_a" || args.Label != "Database" || args.Mode != portforward.ModeLocal || args.LocalPort != 15432 ||
		args.DestinationHost != "10.0.0.5" || args.DestinationPort != 5432 || args.BindAddress != "0.0.0.0" || !args.AutoStart || !args.Resume {
		t.Fatalf("decoded create = %+v", args)
	}
	if _, err := DecodeForwardCreate([]byte(`{"host_id":"host_a","label":"Proxy","mode":"socks5","local_port":1080}`)); err != nil {
		t.Fatalf("socks5 create: %v", err)
	}
	if args, err := DecodeForwardCreate([]byte(`{"host_id":"host_a","label":"Local","mode":"http-connect","local_port":8080}`)); err != nil || args.Mode != portforward.ModeHTTPConnect {
		t.Fatalf("http-connect create = %+v, %v", args, err)
	}
	if args, err := DecodeForwardCreate([]byte(`{"host_id":"host_a","label":"Remote","mode":"remote","local_port":8080,"destination_host":"127.0.0.1","destination_port":80}`)); err != nil || args.Mode != portforward.ModeRemote {
		t.Fatalf("remote create = %+v, %v", args, err)
	}
	if args, err := DecodeForwardCreate([]byte(`{"host_id":"host_a","label":"Remote proxy","mode":"remote-socks5","local_port":1080}`)); err != nil || args.Mode != portforward.ModeRemoteSOCKS5 || args.DestinationHost != "" || args.DestinationPort != 0 {
		t.Fatalf("remote-socks5 create = %+v, %v", args, err)
	}
	for _, raw := range []string{
		`{}`,
		`{"label":"Database","local_port":15432,"destination_host":"10.0.0.5","destination_port":5432}`,
		`{"host_id":"host_a","local_port":15432,"destination_host":"10.0.0.5","destination_port":5432}`,
		`{"host_id":"host_a","label":"Database","destination_host":"10.0.0.5","destination_port":5432}`,
		`{"host_id":"host_a","label":"Database","mode":"bogus","local_port":15432}`,
		`{"host_id":"host_a","label":"Database","local_port":0,"destination_host":"10.0.0.5","destination_port":5432}`,
		`{"host_id":"host_a","label":"Database","local_port":65536,"destination_host":"10.0.0.5","destination_port":5432}`,
		`{"host_id":"host_a","label":"Database","local_port":15432}`,
		`{"host_id":"host_a","label":"Database","local_port":15432,"destination_host":"10.0.0.5"}`,
		`{"host_id":"host_a","label":"Database","local_port":15432,"destination_host":"bad host","destination_port":5432}`,
		`{"host_id":"host_a","label":"Proxy","mode":"socks5","local_port":1080,"destination_host":"10.0.0.5"}`,
		`{"host_id":"host_a","label":"Remote proxy","mode":"remote-socks5","local_port":1080,"destination_host":"10.0.0.5"}`,
		`{"host_id":"host_a","label":"Database","local_port":15432,"destination_host":"10.0.0.5","destination_port":5432,"bind_address":"not-an-ip"}`,
		`{"host_id":"host_a","label":"Database","local_port":15432,"destination_host":"10.0.0.5","destination_port":5432,"other":1}`,
	} {
		if _, err := DecodeForwardCreate([]byte(raw)); err == nil {
			t.Fatalf("accepted create %s", raw)
		}
	}
	remove, err := DecodeForwardRemove([]byte(`{"forward_id":3}`))
	if err != nil || remove.ForwardID != 3 {
		t.Fatalf("decoded remove = %+v, %v", remove, err)
	}
	for _, raw := range []string{`{}`, `{"forward_id":0}`, `{"forward_id":3,"other":1}`} {
		if _, err := DecodeForwardRemove([]byte(raw)); err == nil {
			t.Fatalf("accepted remove %s", raw)
		}
	}
}
