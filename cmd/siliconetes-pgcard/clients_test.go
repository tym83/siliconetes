package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/lib/pq"

	"github.com/tym83/siliconetes/pkg/pgcard"
)

// startCard runs one card instance on a free local port.
func startCard(t *testing.T) (string, *Instance) {
	t.Helper()
	card := pgcard.New()
	t.Cleanup(card.Close)
	m, _ := startCardOn(t, card)
	return m.addr, m.in
}

type started struct {
	addr string
	in   *Instance
}

// startCardOn starts a manager with one instance "test" on a free port.
func startCardOn(t *testing.T, card *pgcard.Card) (started, *Manager) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	m := newManager(card, t.TempDir(), "127.0.0.1", port+1)
	in, _, err := m.Ensure("test", port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Remove("test") })
	return started{fmt.Sprintf("127.0.0.1:%d", port), in}, m
}

// TestPgx drives the extended protocol: prepared statements with typed
// parameters, binary results, batches and transactions.
func TestPgx(t *testing.T) {
	addr, _ := startCard(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, "postgres://postgres@"+addr+"/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err := c.Exec(ctx, "CREATE TABLE kv (k int8 not null, v text, ok bool)"); err != nil {
		t.Fatal(err)
	}
	for i := int64(0); i < 500; i++ {
		if _, err := c.Exec(ctx, "INSERT INTO kv VALUES ($1, $2, $3)", i, fmt.Sprintf("v%d", i), i%2 == 0); err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	if err := c.QueryRow(ctx, "SELECT count(*) FROM kv WHERE k >= $1 AND k < $2", int64(100), int64(200)).Scan(&n); err != nil || n != 100 {
		t.Fatalf("count: %d %v", n, err)
	}
	rows, err := c.Query(ctx, "SELECT k, v, ok FROM kv WHERE k > $1 ORDER BY k DESC LIMIT 3", int64(10))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var k int64
		var v string
		var ok bool
		if err := rows.Scan(&k, &v, &ok); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d/%s/%v", k, v, ok))
	}
	if rows.Err() != nil || fmt.Sprint(got) != "[499/v499/false 498/v498/true 497/v497/false]" {
		t.Fatalf("rows: %v %v", got, rows.Err())
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE kv SET v = $1 WHERE k = $2", "changed", int64(7)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var v string
	if err := c.QueryRow(ctx, "SELECT v FROM kv WHERE k = 7").Scan(&v); err != nil || v != "v7" {
		t.Fatalf("after rollback: %q %v", v, err)
	}
	b := &pgx.Batch{}
	b.Queue("DELETE FROM kv WHERE k < $1", int64(250))
	b.Queue("SELECT count(*) FROM kv")
	br := c.SendBatch(ctx, b)
	if _, err := br.Exec(); err != nil {
		t.Fatal(err)
	}
	if err := br.QueryRow().Scan(&n); err != nil || n != 250 {
		t.Fatalf("batch count: %d %v", n, err)
	}
	br.Close()
	_, err = c.Exec(ctx, "INSERT INTO kv VALUES ($1, 'x', true)", "notanumber")
	if err == nil {
		t.Fatal("expected an error for a bad parameter")
	}
	if err := c.QueryRow(ctx, "SELECT 1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("connection unusable after error: %v", err)
	}
	t.Logf("pgx: ok; last error as expected: %v", err)
}

// TestLibPQ uses database/sql with lib/pq, which prepares unnamed statements.
func TestLibPQ(t *testing.T) {
	addr, _ := startCard(t)
	db, err := sql.Open("postgres", "postgres://postgres@"+addr+"/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t (id int4, name text)"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := db.Exec("INSERT INTO t VALUES ($1, $2)", i, fmt.Sprintf("n%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var sum int64
	if err := db.QueryRow("SELECT sum(id) FROM t WHERE id < $1", 10).Scan(&sum); err != nil || sum != 45 {
		t.Fatalf("sum: %d %v", sum, err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("DELETE FROM t WHERE id >= $1", 25); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 25 {
		t.Fatalf("count: %d %v", n, err)
	}
	var name string
	if err := db.QueryRow("SELECT name FROM t WHERE id = $1", 3).Scan(&name); err != nil || name != "n3" {
		t.Fatalf("name: %q %v", name, err)
	}
}
