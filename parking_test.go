package parkinglot

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParkAvailabilityAndFullLot(t *testing.T) {
	p := NewParking(2, map[VehicleType]int{
		TwoWheeler: 1,
		Car:        1,
		Truck:      0,
	})

	if _, err := p.Park("", Car); err == nil {
		t.Fatalf("expected error for empty plate")
	}
	if _, err := p.Park("DL01AA1111", VehicleType("PLANE")); err == nil {
		t.Fatalf("expected error for invalid vehicle type")
	}

	avail := p.Availability()
	if len(avail) != 2 || avail[0][Car] != 1 || avail[1][Car] != 1 || avail[0][Truck] != 0 {
		t.Fatalf("unexpected initial availability: %+v", avail)
	}

	t1, err := p.Park("DL01AA0001", Car)
	if err != nil {
		t.Fatalf("park car 1: %v", err)
	}
	t2, err := p.Park("DL01AA0002", Car)
	if err != nil {
		t.Fatalf("park car 2: %v", err)
	}
	if t1.ID == t2.ID {
		t.Fatalf("expected distinct ticket IDs, got %d", t1.ID)
	}

	if _, err := p.Park("DL01AA0003", Car); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull, got %v", err)
	}
	if _, err := p.Park("DL01TR0001", Truck); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull for 0 truck spots, got %v", err)
	}

	avail = p.Availability()
	if avail[0][Car] != 0 || avail[1][Car] != 0 || avail[0][TwoWheeler] != 1 {
		t.Fatalf("unexpected availability after filling cars: %+v", avail)
	}
}

func TestDuplicatePlateAndReentry(t *testing.T) {
	p := NewParking(1, map[VehicleType]int{Car: 1})

	t1, err := p.Park("DL01BB1234", Car)
	if err != nil {
		t.Fatalf("first park failed: %v", err)
	}
	if _, err := p.Park("DL01BB1234", Car); !errors.Is(err, ErrDuplicatePlate) {
		t.Fatalf("expected ErrDuplicatePlate, got %v", err)
	}

	if _, err := p.Unpark(t1.ID, t1.EntryTime.Add(2*time.Hour)); err != nil {
		t.Fatalf("unpark failed: %v", err)
	}

	// Same plate should be allowed to re-enter after unparking.
	t2, err := p.Park("DL01BB1234", Car)
	if err != nil {
		t.Fatalf("re-entry after unpark failed: %v", err)
	}
	if t2.ID == t1.ID {
		t.Fatalf("expected new ticket ID on re-entry")
	}
}

func TestUnparkValidationAndDoubleUnpark(t *testing.T) {
	p := NewParking(1, map[VehicleType]int{Car: 1})

	if _, err := p.Unpark(999, time.Now()); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for unknown ticket, got %v", err)
	}

	t1, err := p.Park("DL01CC0001", Car)
	if err != nil {
		t.Fatalf("park 1 failed: %v", err)
	}

	if _, err := p.Unpark(t1.ID, t1.EntryTime.Add(-time.Minute)); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for exit before entry, got %v", err)
	}

	if _, err := p.Unpark(t1.ID, t1.EntryTime.Add(time.Hour)); err != nil {
		t.Fatalf("valid unpark failed: %v", err)
	}

	// Park a second car in the freed spot, then attempt stale double-unpark on t1.
	t2, err := p.Park("DL01CC0002", Car)
	if err != nil {
		t.Fatalf("park 2 failed: %v", err)
	}
	if _, err := p.Unpark(t1.ID, t1.EntryTime.Add(2*time.Hour)); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket on double unpark, got %v", err)
	}

	avail := p.Availability()
	if avail[0][Car] != 0 {
		t.Fatalf("double unpark corrupted occupied spot for %s; avail=%+v", t2.Plate, avail)
	}
}

func TestPricingSlabs(t *testing.T) {
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		dur  time.Duration
		want int
	}{
		{0, 0},
		{time.Minute, 15},
		{6 * time.Hour, 15},
		{6*time.Hour + time.Minute, 25},
		{12 * time.Hour, 25},
		{12*time.Hour + time.Minute, 30},
		{24 * time.Hour, 30},
		{27 * time.Hour, 45},
	}

	for _, tc := range cases {
		got, gotDur := calculatePrice(base, base.Add(tc.dur))
		if got != tc.want || gotDur != tc.dur {
			t.Errorf("dur=%v: got (%d, %v), want (%d, %v)", tc.dur, got, gotDur, tc.want, tc.dur)
		}
	}
}

func TestConcurrencyRace(t *testing.T) {
	const floors = 3
	const carsPerFloor = 4
	const totalSpots = floors * carsPerFloor

	p := NewParking(floors, map[VehicleType]int{Car: carsPerFloor})

	// 1. 40 concurrent unique Park calls for 12 spots: exactly 12 succeed, 28 get ErrParkingFull, zero spot collisions.
	var wg sync.WaitGroup
	ticketsCh := make(chan *Ticket, 40)
	var fullCount atomic.Int32

	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tkt, err := p.Park(fmt.Sprintf("CAR-%02d", id), Car)
			if err != nil {
				if errors.Is(err, ErrParkingFull) {
					fullCount.Add(1)
					return
				}
				t.Errorf("unexpected park error: %v", err)
				return
			}
			ticketsCh <- tkt
		}(i)
	}
	wg.Wait()
	close(ticketsCh)

	var parked []*Ticket
	seenSpots := make(map[string]bool)
	for tkt := range ticketsCh {
		parked = append(parked, tkt)
		key := fmt.Sprintf("%p:%s", tkt.Floor, tkt.SpotID)
		if seenSpots[key] {
			t.Fatalf("double-assigned spot %s", key)
		}
		seenSpots[key] = true
	}
	if len(parked) != totalSpots || fullCount.Load() != 40-totalSpots {
		t.Fatalf("parked=%d full=%d, want %d/%d", len(parked), fullCount.Load(), totalSpots, 40-totalSpots)
	}

	// 2. Concurrent double-Unpark on every ticket + Availability reads: each ticket unparks once.
	var unparkSuccess atomic.Int32
	for _, tkt := range parked {
		for g := 0; g < 3; g++ {
			wg.Add(1)
			go func(tk *Ticket) {
				defer wg.Done()
				_ = p.Availability()
				if _, err := p.Unpark(tk.ID, tk.EntryTime.Add(time.Hour)); err == nil {
					unparkSuccess.Add(1)
				}
			}(tkt)
		}
	}
	wg.Wait()

	if unparkSuccess.Load() != totalSpots {
		t.Fatalf("expected %d successful unparks, got %d", totalSpots, unparkSuccess.Load())
	}
	avail := p.Availability()
	for i, fl := range avail {
		if fl[Car] != carsPerFloor {
			t.Fatalf("floor %d car spots=%d, want %d", i, fl[Car], carsPerFloor)
		}
	}
}

func TestPerFloorConcurrentSamePlate(t *testing.T) {
	p := NewParking(3, map[VehicleType]int{Car: 5})

	var wg sync.WaitGroup
	var okCount, dupCount atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Park("SAME-PLATE", Car)
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, ErrDuplicatePlate) {
				dupCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 1 || dupCount.Load() != 19 {
		t.Fatalf("same-plate race: ok=%d dup=%d, want 1/19", okCount.Load(), dupCount.Load())
	}
}

func TestPerFloorFullRollbackAllowsLaterEntry(t *testing.T) {
	p := NewParking(2, map[VehicleType]int{Car: 1})

	t1, err := p.Park("FILL-1", Car)
	if err != nil {
		t.Fatalf("fill 1: %v", err)
	}
	if _, err := p.Park("FILL-2", Car); err != nil {
		t.Fatalf("fill 2: %v", err)
	}

	// Must fail with ErrParkingFull AND roll back activePlates["RETRY-CAR"].
	if _, err := p.Park("RETRY-CAR", Car); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull, got %v", err)
	}

	if _, err := p.Unpark(t1.ID, t1.EntryTime.Add(time.Hour)); err != nil {
		t.Fatalf("unpark fill 1: %v", err)
	}

	if _, err := p.Park("RETRY-CAR", Car); err != nil {
		t.Fatalf("park RETRY-CAR after unpark failed (rollback bug?): %v", err)
	}
}

func TestPerFloorParkUnparkStress(t *testing.T) {
	p := NewParking(8, map[VehicleType]int{TwoWheeler: 10, Car: 10, Truck: 5})

	var wg sync.WaitGroup
	for g := 0; g < 60; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			plate := fmt.Sprintf("STRESS-%02d", id)
			for round := 0; round < 5; round++ {
				tkt, err := p.Park(plate, Car)
				if err != nil {
					t.Errorf("round %d park %s: %v", round, plate, err)
					return
				}
				_ = p.Availability()
				if _, err := p.Unpark(tkt.ID, tkt.EntryTime.Add(2*time.Hour)); err != nil {
					t.Errorf("round %d unpark %s: %v", round, plate, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	avail := p.Availability()
	for i, fl := range avail {
		if fl[Car] != 10 || fl[TwoWheeler] != 10 || fl[Truck] != 5 {
			t.Fatalf("floor %d leaked spot after stress: %+v", i, fl)
		}
	}
}

func TestOverflowExactFirstThenQuota(t *testing.T) {
	// 2 floors, each: 1 TwoWheeler, 3 Car (quota 1 TwoWheeler overflow), 3 Truck (quota 1 Car overflow).
	p := NewParking(2, map[VehicleType]int{
		TwoWheeler: 1,
		Car:        3,
		Truck:      3,
	})

	// 1. First 2 TwoWheelers must take exact TwoWheeler spots (0 Car spots used).
	if _, err := p.Park("BIKE-1", TwoWheeler); err != nil {
		t.Fatalf("bike 1: %v", err)
	}
	if _, err := p.Park("BIKE-2", TwoWheeler); err != nil {
		t.Fatalf("bike 2: %v", err)
	}
	avail := p.Availability()
	if avail[0][TwoWheeler] != 0 || avail[1][TwoWheeler] != 0 || avail[0][Car] != 3 || avail[1][Car] != 3 {
		t.Fatalf("expected exact bike spots taken first, got avail=%+v", avail)
	}

	// 2. Park 1 Car first; quota still allows 1 TwoWheeler per floor in Car spots.
	if _, err := p.Park("CAR-1", Car); err != nil {
		t.Fatalf("car 1: %v", err)
	}

	// 3. Next 2 TwoWheelers overflow into Car spots (1 per floor); 5th must fail (quota reached, never Truck).
	if _, err := p.Park("BIKE-3", TwoWheeler); err != nil {
		t.Fatalf("bike 3 overflow: %v", err)
	}
	if _, err := p.Park("BIKE-4", TwoWheeler); err != nil {
		t.Fatalf("bike 4 overflow: %v", err)
	}
	if _, err := p.Park("BIKE-5", TwoWheeler); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull when bike overflow quota full, got %v", err)
	}

	// 4. Remaining 3 Car spots fill + 2 Car->Truck overflow spots fill; 7th total Car fails.
	for i := 2; i <= 6; i++ {
		if _, err := p.Park(fmt.Sprintf("CAR-%d", i), Car); err != nil {
			t.Fatalf("car %d: %v", i, err)
		}
	}
	if _, err := p.Park("CAR-7", Car); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull when car overflow quota into truck full, got %v", err)
	}

	// 5. Remaining 4 Truck spots (2 per floor) must still be available for Trucks.
	for i := 1; i <= 4; i++ {
		if _, err := p.Park(fmt.Sprintf("TRUCK-%d", i), Truck); err != nil {
			t.Fatalf("truck %d: %v", i, err)
		}
	}
	if _, err := p.Park("TRUCK-5", Truck); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull for 5th truck, got %v", err)
	}
}

func TestOverflowUnparkFreesQuota(t *testing.T) {
	p := NewParking(1, map[VehicleType]int{TwoWheeler: 0, Car: 3, Truck: 0})

	b1, err := p.Park("BIKE-OV-1", TwoWheeler)
	if err != nil {
		t.Fatalf("bike overflow 1: %v", err)
	}
	if _, err := p.Park("BIKE-OV-2", TwoWheeler); !errors.Is(err, ErrParkingFull) {
		t.Fatalf("expected ErrParkingFull for 2nd overflow bike, got %v", err)
	}

	if _, err := p.Unpark(b1.ID, b1.EntryTime.Add(time.Hour)); err != nil {
		t.Fatalf("unpark overflow bike: %v", err)
	}

	if _, err := p.Park("BIKE-OV-3", TwoWheeler); err != nil {
		t.Fatalf("expected overflow quota to free after unpark, got %v", err)
	}
}

func TestOverflowConcurrencyRace(t *testing.T) {
	// 6 Car spots => quota allows at most 2 TwoWheelers concurrently.
	p := NewParking(1, map[VehicleType]int{TwoWheeler: 0, Car: 6, Truck: 0})

	var wg sync.WaitGroup
	var okCount, fullCount atomic.Int32
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, err := p.Park(fmt.Sprintf("RACE-BIKE-%d", id), TwoWheeler)
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, ErrParkingFull) {
				fullCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()

	if okCount.Load() != 2 || fullCount.Load() != 8 {
		t.Fatalf("overflow concurrency: ok=%d full=%d, want 2/8", okCount.Load(), fullCount.Load())
	}
}

func TestTrafficSimulation(t *testing.T) {
	p := NewParking(3, map[VehicleType]int{
		TwoWheeler: 2,
		Car:        6,
		Truck:      3,
	})

	const workers = 48
	const runFor = 1 * time.Second
	deadline := time.Now().Add(runFor)

	var bikeOK, bikeReject, bikeOverflow atomic.Int64
	var carOK, carReject, carOverflow atomic.Int64
	var truckOK, truckReject atomic.Int64
	var unparked, revenue atomic.Int64
	var wg sync.WaitGroup

	// Realistic rush-hour mix: 50% TwoWheelers, 35% Cars, 15% Trucks.
	pickType := func(n int) VehicleType {
		r := n % 20
		switch {
		case r < 10:
			return TwoWheeler
		case r < 17:
			return Car
		default:
			return Truck
		}
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			seq := 0
			for time.Now().Before(deadline) {
				seq++
				vt := pickType(id*7 + seq)
				plate := fmt.Sprintf("SIM-%d-%d", id, seq)
				tkt, err := p.Park(plate, vt)
				if err != nil {
					switch vt {
					case TwoWheeler:
						bikeReject.Add(1)
					case Car:
						carReject.Add(1)
					case Truck:
						truckReject.Add(1)
					}
					time.Sleep(10 * time.Millisecond)
					continue
				}

				isOverflow := !strings.Contains(tkt.SpotID, string(vt))
				switch vt {
				case TwoWheeler:
					bikeOK.Add(1)
					if isOverflow {
						bikeOverflow.Add(1)
					}
				case Car:
					carOK.Add(1)
					if isOverflow {
						carOverflow.Add(1)
					}
				case Truck:
					truckOK.Add(1)
				}

				stay := time.Duration(25+(id+seq)%35) * time.Millisecond
				time.Sleep(stay)
				rcpt, err := p.Unpark(tkt.ID, tkt.EntryTime.Add(time.Duration(1+(seq%14))*time.Hour))
				if err == nil {
					unparked.Add(1)
					revenue.Add(int64(rcpt.Amount))
				}
			}
		}(w)
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	tick := 0
	for {
		select {
		case <-done:
			avail := p.Availability()
			t.Logf("FINAL  bikes=%d(ov=%d,rej=%d) cars=%d(ov=%d,rej=%d) trucks=%d(rej=%d) unparked=%d rev=₹%d avail=%v",
				bikeOK.Load(), bikeOverflow.Load(), bikeReject.Load(),
				carOK.Load(), carOverflow.Load(), carReject.Load(),
				truckOK.Load(), truckReject.Load(),
				unparked.Load(), revenue.Load(), avail)
			return
		case <-ticker.C:
			tick += 250
			avail := p.Availability()
			t.Logf("t=%4dms bikes=%d(ov=%d,rej=%d) cars=%d(ov=%d,rej=%d) trucks=%d(rej=%d) rev=₹%d avail=%v",
				tick,
				bikeOK.Load(), bikeOverflow.Load(), bikeReject.Load(),
				carOK.Load(), carOverflow.Load(), carReject.Load(),
				truckOK.Load(), truckReject.Load(),
				revenue.Load(), avail)
		}
	}
}

func BenchmarkParkUnpark(b *testing.B) {
	p := NewParking(8, map[VehicleType]int{
		TwoWheeler: 20,
		Car:        30,
		Truck:      10,
	})
	var seq atomic.Int64

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			id := seq.Add(1)
			plate := fmt.Sprintf("BM-%d", id)
			tkt, err := p.Park(plate, Car)
			if err != nil {
				continue
			}
			_, _ = p.Unpark(tkt.ID, tkt.EntryTime.Add(2*time.Hour))
		}
	})
}
