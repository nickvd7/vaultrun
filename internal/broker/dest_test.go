package broker

import "testing"

func TestPostgresHost(t *testing.T) {
	host, err := PostgresHost("postgres://app:secret@db.internal:5432/claims?sslmode=require")
	if err != nil || host != "db.internal" {
		t.Fatalf("url dsn: %q %v", host, err)
	}
	host, err = PostgresHost("host=10.0.0.8 port=5432 user=app password=secret dbname=claims")
	if err != nil || host != "10.0.0.8" {
		t.Fatalf("keyword dsn: %q %v", host, err)
	}
	if _, err := PostgresHost("user=app password=secret"); err == nil {
		t.Fatal("expected missing host")
	}
}

func TestMongoHost(t *testing.T) {
	host, err := MongoHost("mongodb+srv://app:secret@cluster.example.net/claims")
	if err != nil || host != "cluster.example.net" {
		t.Fatalf("srv: %q %v", host, err)
	}
	if _, err := MongoHost("mongodb://a.example,b.example/claims"); err == nil {
		t.Fatal("expected multi-host rejection")
	}
}

func TestS3HostsAndAllowlist(t *testing.T) {
	hosts, err := S3Hosts("claims", "eu-west-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := AnyHostAllowed(hosts, []string{"claims.s3.eu-west-1.amazonaws.com"}); err != nil {
		t.Fatal(err)
	}
	if err := AnyHostAllowed(hosts, []string{"api.example.com"}); err == nil {
		t.Fatal("other host must deny")
	}
	if err := DestinationAllowed("169.254.169.254", []string{"169.254.169.254"}); err == nil {
		t.Fatal("metadata address must stay refused")
	}
	if err := DestinationAllowed("db.example", nil); err == nil {
		t.Fatal("empty allowlist must deny")
	}
}

func TestPrivateHostAllowedWhenListed(t *testing.T) {
	if err := DestinationAllowed("10.0.0.8", []string{"10.0.0.8"}); err != nil {
		t.Fatal(err)
	}
}
