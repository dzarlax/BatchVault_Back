package receipts

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func amtGroup(unit, quantity string, total int64) Group {
	return Group{Unit: unit, Quantity: quantity, TotalMinor: total, Lines: []Line{{Quantity: quantity, TotalMinor: total}}}
}

func TestAllocate(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		group                        Group
		selected, packSize, packUnit string
		quantity, unit               string
		total                        int64
	}{
		{"butter", amtGroup("pcs", "1", 26999), "1", "250", "g", "250", "g", 26999},
		{"sauce", amtGroup("pcs", "6", 240000), "6", "1", "l", "6000", "ml", 240000},
		{"split meat", amtGroup("kg", "5", 350000), "4", "1", "kg", "4000", "g", 280000},
		{"decimal comma", amtGroup("kg", "1.25", 94875), "0,25", "1", "kg", "250", "g", 18975},
		{"confirmed unknown", amtGroup("unknown", "2", 333), "1", "0.125", "l", "125", "ml", 167},
		{"piece packs", amtGroup("pcs", "2", 500), "1", "12", "pcs", "12", "pcs", 250},
		{"explicit free", amtGroup("ml", "2", 0), "0.1", "1", "ml", "0.1", "ml", 0},
		{"below half", amtGroup("g", "3", 1), "1", "1", "g", "1", "g", 0},
		{"large exact half", amtGroup("g", "2", math.MaxInt64), "1", "1", "g", "1", "g", 1 << 62},
		{"smallest product", amtGroup("unknown", "0.000000001", 123), "0.000000001", "0.000000001", "g", "0.000000000000000001", "g", 123},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Allocate(tc.group, tc.selected, tc.packSize, tc.packUnit)
			if err != nil || got.Quantity != tc.quantity || got.Unit != tc.unit || got.TotalMinor != tc.total || len(got.Lines) != 1 || got.Lines[0].Quantity != got.Quantity || got.Lines[0].TotalMinor != got.TotalMinor {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestAllocatePreservesSourceOrderAndLineDiscount(t *testing.T) {
	group := Group{Unit: "pcs", Quantity: "5", UnitPrice: "1.00", TotalMinor: 497, Lines: []Line{
		{Quantity: "2", TotalMinor: 198}, {Quantity: "2", TotalMinor: 199}, {Quantity: "1", TotalMinor: 100},
	}}
	got, err := Allocate(group, "3", "0.25", "kg")
	want := Allocation{Quantity: "750", Unit: "g", TotalMinor: 298, Lines: []Part{
		{Index: 0, Selected: "2", Quantity: "500", TotalMinor: 198}, {Index: 1, Selected: "1", Quantity: "250", TotalMinor: 100},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	group.Lines[2].TotalMinor++
	if _, err := Allocate(group, "1", "1", "pcs"); err == nil {
		t.Fatal("accepted inconsistent excluded line")
	}
}

func TestAllocateRejectsInvalidSelections(t *testing.T) {
	for _, s := range []string{"", "0", "-1", "NaN", "1/2", "1e0", "0x1", "1.2.3", ".5", "1.0000000001", strings.Repeat("1", 1000)} {
		if _, err := Allocate(amtGroup("g", "2", 100), s, "1", "g"); err == nil {
			t.Errorf("accepted invalid quantity %q", s)
		}
	}
	for _, tc := range []struct {
		group                Group
		selected, size, unit string
	}{
		{amtGroup("pcs", "2", 100), "1.5", "1", "g"},
		{amtGroup("pcs", "2.1", 100), "1", "1", "g"},
		{amtGroup("pcs", "2", 100), "1", "1.5", "pcs"},
		{amtGroup("pcs", "2", 100), "1", "", "g"},
		{amtGroup("unknown", "2", 100), "1", "1", ""},
		{amtGroup("unknown", "2", 100), "1.5", "1", "pcs"},
		{amtGroup("g", "2", 100), "3", "1", "g"},
		{amtGroup("g", "2", 100), "2", "1", "ml"},
		{amtGroup("kg", "2", 100), "2", "1000", "g"},
		{amtGroup("l", "2", 100), "2", "2", "l"},
		{amtGroup("lb", "2", 100), "1", "1", "lb"},
		{amtGroup("pcs", "2", -1), "1", "1", "pcs"},
		{Group{Unit: "g", Quantity: "2", Lines: []Line{{Quantity: "1"}}}, "1", "1", "g"},
		{Group{Unit: "g", Quantity: "1"}, "1", "1", "g"},
	} {
		if _, err := Allocate(tc.group, tc.selected, tc.size, tc.unit); err == nil {
			t.Errorf("accepted invalid selection %+v", tc)
		}
	}
}

func TestCombineNormalizesAndSumsOnce(t *testing.T) {
	a, err := Allocate(amtGroup("kg", "1", 60000), "1", "1", "kg")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Allocate(amtGroup("g", "2000", 150000), "2000", "1", "g")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := Combine(Allocation{}, a)
	if err != nil || !reflect.DeepEqual(acc, a) {
		t.Fatalf("invalid initial accumulation %+v, %v", acc, err)
	}
	got, err := Combine(acc, b)
	if err != nil || got.Quantity != "3000" || got.Unit != "g" || got.TotalMinor != 210000 || len(got.Lines) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, bad := range []Allocation{
		{Unit: "ml", Quantity: "2"}, {Unit: "g", Quantity: "-1"}, {Unit: "g", Quantity: "1", TotalMinor: math.MaxInt64}, {Unit: "g", Quantity: "1", TotalMinor: -1}, {Unit: "g", Quantity: "0"},
	} {
		if _, err := Combine(acc, bad); err == nil {
			t.Errorf("combined invalid values %+v", bad)
		}
	}
}
