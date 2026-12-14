package receipts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

const testFiscalHost = "https://suf.purs.gov.rs"
const testFiscalURL = testFiscalHost + "/v/?vl=YWJjZA%3D%3D"

func TestFiscalURL(t *testing.T) {
	for _, s := range []string{testFiscalURL, testFiscalHost + "/v/?vl=YWJjZA==", "https://SUF.PURS.GOV.RS/v/?vl=YWJjZA=="} {
		if got, err := fiscalURL(s); err != nil || got != testFiscalURL {
			t.Error("valid verification URL rejected")
		}
	}
	for _, s := range []string{
		"", "http://suf.purs.gov.rs/v/?vl=Zg==", "https://user@suf.purs.gov.rs/v/?vl=Zg==",
		testFiscalHost + ".example/v/?vl=Zg==", testFiscalHost + ":443/v/?vl=Zg==", testFiscalHost + "/%76/?vl=Zg==",
		testFiscalHost + "/v/?vl=", testFiscalHost + "/v/?vl=invalid", testFiscalHost + "/v/?other=Zg==",
		testFiscalURL + "#fragment", testFiscalURL + "&vl=Zg==", testFiscalURL + "&extra",
		testFiscalURL + "%0D%0A", testFiscalHost + "/v/?vl=" + strings.Repeat("A", 4096),
	} {
		if _, err := fiscalURL(s); !errors.Is(err, ErrInvalid) {
			t.Error("invalid verification URL accepted")
		}
	}
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "10.0.0.1", "172.16.0.1", "192.168.0.1", "169.254.169.254", "100.64.1.1", "192.0.2.1", "198.18.1.1", "224.0.0.1", "240.0.0.1", "::1", "::ffff:10.1.1.1"} {
		if publicFiscalIP(netip.MustParseAddr(ip)) {
			t.Errorf("allowed reserved address %s", ip)
		}
	}
	if !publicFiscalIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public address rejected")
	}
	if _, err := dialFiscal(context.Background(), "tcp", "example.com:443"); err != ErrInvalid {
		t.Fatal("unexpected host accepted")
	}
}

type fiscalStub func(*http.Request) (*http.Response, error)

func (f fiscalStub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFiscalTransport(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{200, strings.Repeat("x", maxFiscalBody+1), ErrUnavailable},
		{200, "not json", ErrInvalid}, {202, "", ErrPending}, {404, "", ErrInvalid}, {500, "", ErrUnavailable},
		{429, "", ErrUnavailable}, {302, "", ErrUnavailable}, {0, "", ErrUnavailable},
	} {
		calls := 0
		client := *fiscalClient
		client.Transport = fiscalStub(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Method != "GET" || req.URL.String() != testFiscalURL || req.Header.Get("Accept") != "application/json" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
				t.Fatal("unexpected outgoing request")
			}
			if tc.status == 0 {
				return nil, errors.New(req.URL.String())
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{"Location": {"https://example.org/"}}}, nil
		})
		if _, err := verifyFiscal(context.Background(), testFiscalURL, &client); err != tc.want || calls != 1 {
			t.Errorf("status %d, expected sanitized error %v and one call, got %v and %d", tc.status, tc.want, err, calls)
		}
	}
}

func fiscalFixture(total string, items ...string) string {
	return fmt.Sprintf(`{"isValid":true,"invoiceRequest":{"taxId":"123456789","businessName":"Demo store","invoiceType":0,"transactionType":0,"items":[%s]},"invoiceResult":{"sdcTime":"2026-12-12T12:08:00+01:00","invoiceNumber":"TEST-1","totalAmount":%s}}`, strings.Join(items, ","), total)
}
func fiscalRow(name, qty, price, total string) string {
	return fmt.Sprintf(`{"name":%q,"gtin":"","quantity":%s,"unitPrice":%s,"totalPrice":%s}`, name, qty, price, total)
}

func TestFiscalMultiLineGrouping(t *testing.T) {
	water := fiscalRow("Water/KOM/000123", "12", "22.9900", "275.88")
	soda := fiscalRow("Soda/KOM/000124", "1", "99.99", "99.99")
	socks := fiscalRow("Socks/KOM/000125", "1", "449.99", "449.99")
	raw := fiscalFixture("2544.66", water, water, fiscalRow("Water/KOM/000123", "1", "22.99", "22.99"),
		fiscalRow("Snack/KOM/000126", "1", "299.99", "299.99"), fiscalRow("Butter/KOM/000127", "1", "269.99", "269.99"),
		soda, soda, soda, soda, soda, socks, socks)
	inv, err := parseFiscal([]byte(raw))
	if err != nil || len(inv.Groups) != 5 || inv.TotalMinor != 254466 || inv.Number != "TEST-1" || inv.PIB != "123456789" || inv.Merchant != "Demo store" || inv.FiscalTime.UTC().Hour() != 11 {
		t.Fatalf("unexpected receipt %+v %v", inv, err)
	}
	first := inv.Groups[0]
	if first.Quantity != "25" || first.Code != "000123" || first.Name != "Water/KOM/000123" || first.Unit != "pcs" || first.UnitPrice != "22.99" || first.TotalMinor != 57475 || len(first.Lines) != 3 || first.Lines[2].Quantity != "1" {
		t.Errorf("unexpected grouping %+v", first)
	}
	if len(inv.Groups[2].Lines) != 1 || inv.Groups[2].Lines[0].TotalMinor != 26999 {
		t.Error("single lines must also be preserved")
	}
}

func TestFiscalMeasuredAndUnknownUnits(t *testing.T) {
	raw := fiscalFixture("298.76", fiscalRow("Meat / KG", `"1,25"`, "79.00", "98.75"),
		fiscalRow("Meat / KG", "2", "100", "200"), fiscalRow("Herbs/g", "1", "0.005", "0.01"), fiscalRow("Sauce 500ml", "1", "0", "0"))
	inv, err := parseFiscal([]byte(raw))
	if err != nil || len(inv.Groups) != 4 || inv.Groups[0].Unit != "kg" || inv.Groups[0].Quantity != "1.25" || inv.Groups[2].UnitPrice != "0.005" || inv.Groups[3].Unit != "unknown" {
		t.Fatalf("unexpected measurement %+v %v", inv, err)
	}
	for name, unit := range map[string]string{"Milk/L": "l", "Sauce/ml": "ml", "Water 500 ml/KOM": "pcs", "Bulk/BOX/12": "unknown"} {
		if got, _ := fiscalUnit(name); got != unit {
			t.Errorf("%s expected %s", name, unit)
		}
	}
}

func TestFiscalRejectsUnreconciledOrUnsupported(t *testing.T) {
	raw := fiscalFixture("1", fiscalRow("Product/KOM", "1", "1", "1"))
	for _, pair := range [][2]string{
		{"true", "false"}, {`"invoiceType":0`, `"invoiceType":1`}, {`"invoiceType":0`, `"invoiceType":4`},
		{`"transactionType":0`, `"transactionType":1`}, {`"transactionType":0`, `"transactionType":null`},
		{"2026-12-12T12:08:00+01:00", ""}, {"TEST-1", ""}, {"123456789", ""},
		{`"totalAmount":1`, `"totalAmount":0`}, {`"totalPrice":1`, `"totalPrice":null`}, {`"unitPrice":1`, `"unitPrice":2`},
		{`"quantity":1`, `"quantity":0`}, {`"quantity":1`, `"quantity":1.001`},
	} {
		if _, err := parseFiscal([]byte(strings.Replace(raw, pair[0], pair[1], 1))); err != ErrInvalid {
			t.Errorf("expected rejection for %s", pair[0])
		}
	}
	for _, pending := range []string{`{"isValid":null}`, `{"isValid":true,"invoiceRequest":null}`, fiscalFixture("1")} {
		if _, err := parseFiscal([]byte(pending)); err != ErrPending {
			t.Error("missing pending state")
		}
	}
	journal := strings.Replace(fiscalFixture("1"), `"isValid"`, `"journal":"unverified format","isValid"`, 1)
	if _, err := parseFiscal([]byte(journal)); err != ErrInvalid {
		t.Error("journal-only format should require manual entry")
	}
}
