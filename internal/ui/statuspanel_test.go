package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/test"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/heard"
)

// An activity light is lit in its colour while its binding is true, and has
// a real size whether lit or not.
func TestActivityLightFollowsBinding(t *testing.T) {
	test.NewTempApp(t)
	active := binding.NewBool()
	light := newActivityLight("RX", colorNameRX, colorNameOnRX, active)
	w := test.NewTempWindow(t, light)
	w.Resize(fyne.NewSize(200, 100))

	bg := test.TempWidgetRenderer(t, light).Objects()[0].(*canvas.Rectangle)
	v := fyne.CurrentApp().Settings().ThemeVariant()
	lit := statusColor(light.Theme(), colorNameRX, v)
	for i, on := range []bool{true, false, true} {
		if err := active.Set(on); err != nil {
			t.Fatal(err)
		}
		if (bg.FillColor == lit) != on {
			t.Fatalf("step %d: lit=%v, want %v", i, bg.FillColor == lit, on)
		}
		if s := light.MinSize(); s.Width == 0 || s.Height == 0 {
			t.Fatalf("step %d: light min size %v", i, s)
		}
	}
}

// The status panel's table shows what the Last Heard list holds.
func TestStatusPanelShowsLastHeard(t *testing.T) {
	test.NewTempApp(t)
	a := &App{linkState: binding.NewString(), rxActive: binding.NewBool(), txActive: binding.NewBool()}
	panel := buildStatusPanel(a)
	test.NewTempWindow(t, panel)

	var table *heardTable
	for _, o := range test.LaidOutObjects(panel) {
		if tb, ok := o.(*heardTable); ok {
			table = tb
		}
	}
	if table == nil {
		t.Fatal("no Last Heard table in the status panel")
	}
	// The session passes its Last Heard rows to the listener.
	var heardList heard.List
	heardList.Start(dstar.DVHeader{MyCall: "VK5ACX  ", MyCallSuffix: "ID51", YourCall: "CQCQCQ  "}, true, time.Now())
	appListener{a}.Heard(heardList.Rows())
	waitFor(t, "the table to show the station", func() bool {
		var n int
		var call string
		fyne.DoAndWait(func() {
			n = len(table.rows)
			if n > 0 {
				call = table.rows[0].Callsign
			}
		})
		return n == 1 && call == "VK5ACX"
	})
}

// The table shows at least heardMinRows stations and, given more height (the
// divider dragged down), as many more as fit.
func TestHeardTableShowsRowsThatFit(t *testing.T) {
	test.NewTempApp(t)
	table := newHeardTable()
	rows := make([]heard.Row, 20)
	for i := range rows {
		rows[i] = heard.Row{Time: "12:00:00", Callsign: fmt.Sprintf("K%dAA", i), Target: "REF001 C"}
	}
	table.setRows(rows)
	w := test.NewTempWindow(t, table)
	visible := func() int {
		n := 0
		for _, o := range test.TempWidgetRenderer(t, table).Objects() {
			if tx, ok := o.(*canvas.Text); ok && tx.Visible() && strings.HasPrefix(tx.Text, "K") {
				n++
			}
		}
		return n
	}

	w.SetPadded(false)
	w.Resize(table.MinSize())
	if n := visible(); n != heardMinRows {
		t.Fatalf("at its minimum size the table shows %d stations, want %d", n, heardMinRows)
	}
	w.Resize(fyne.NewSize(400, table.MinSize().Height*4))
	if n := visible(); n != len(rows) {
		t.Fatalf("four times as tall, the table shows %d stations, want all %d", n, len(rows))
	}
	for _, o := range test.TempWidgetRenderer(t, table).Objects() {
		if o.Visible() && o.Position().Y+o.Size().Height > table.Size().Height+1 {
			t.Fatalf("%T drawn past the table's bottom", o)
		}
	}
}

// A message too long for the Message column is cut short with an ellipsis,
// and shown whole once there is room.
func TestHeardTableFitsMessage(t *testing.T) {
	test.NewTempApp(t)
	table := newHeardTable()
	const msg = "Dave in Raleigh, NC!"
	table.setRows([]heard.Row{{Time: "12:00:00", Callsign: "KR4GCQ", Target: "REF001 C", Message: msg}})
	w := test.NewTempWindow(t, table)
	w.SetPadded(false)
	cell := func() *canvas.Text {
		for _, o := range test.TempWidgetRenderer(t, table).Objects() {
			if tx, ok := o.(*canvas.Text); ok && strings.HasPrefix(tx.Text, "Dave") {
				return tx
			}
		}
		t.Fatal("no message cell")
		return nil
	}

	w.Resize(table.MinSize())
	if c := cell(); !strings.HasSuffix(c.Text, "…") || len(c.Text) >= len(msg) || c.MinSize().Width > c.Size().Width+0.5 {
		t.Fatalf("narrow: message %q (%v wide in %v)", c.Text, c.MinSize().Width, c.Size().Width)
	}
	w.Resize(fyne.NewSize(table.MinSize().Width+400, table.MinSize().Height))
	if c := cell(); c.Text != msg {
		t.Fatalf("wide: message %q, want %q", c.Text, msg)
	}
}

// The columns run Time, Callsign, Message, Target, left to right.
func TestHeardTableColumnOrder(t *testing.T) {
	test.NewTempApp(t)
	table := newHeardTable()
	table.setRows([]heard.Row{{Time: "12:00:00", Callsign: "KR4GCQ", Message: "Hi", Target: "REF001 C"}})
	w := test.NewTempWindow(t, table)
	w.Resize(fyne.NewSize(500, table.MinSize().Height))
	x := map[string]float32{}
	for _, o := range test.TempWidgetRenderer(t, table).Objects() {
		if tx, ok := o.(*canvas.Text); ok && tx.Visible() {
			x[tx.Text] = tx.Position().X
		}
	}
	order := []string{"12:00:00", "KR4GCQ", "Hi", "REF001 C"}
	for i := 1; i < len(order); i++ {
		if x[order[i-1]] >= x[order[i]] {
			t.Fatalf("columns at %v, want left to right %v", x, order)
		}
	}
	if x["Message"] != x["Hi"] || x["Target"] != x["REF001 C"] {
		t.Errorf("headers misaligned with their cells: %v", x)
	}
}
