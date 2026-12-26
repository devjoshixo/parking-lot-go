package parkinglot

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

type Parking struct {
	floors       []*Floor
	activePlates map[string]*Vehicle
	tickets      map[int64]*Ticket
	nextTicketID int64
	mu           sync.Mutex
}

type Floor struct {
	spots         map[string]*Spot
	overflowLimit map[VehicleType]int
	overflowUsed  map[VehicleType]int
	mu            sync.Mutex
}

type Spot struct {
	id       string
	spotType VehicleType
	Vehicle  *Vehicle
}

type Vehicle struct {
	Plate string
	Type  VehicleType
}

type VehicleType string

const (
	TwoWheeler VehicleType = "TWO_WHEELER"
	Car        VehicleType = "CAR"
	Truck      VehicleType = "TRUCK"
)

type Ticket struct {
	ID        int64
	Plate     string
	SpotID    string
	Floor     *Floor
	EntryTime time.Time
}

type Receipt struct {
	TicketID  int64
	Plate     string
	EntryTime time.Time
	ExitTime  time.Time
	Duration  time.Duration
	Amount    int
}

var ErrDuplicatePlate = errors.New("vehicle already parked")
var ErrParkingFull = errors.New("no spot free")
var ErrInvalidTicket = errors.New("please provide a valid ticket")

func NewParking(floors int, spotsPerFloor map[VehicleType]int) *Parking {
	newFloors := []*Floor{}

	for i := 0; i < floors; i++ {
		spots := make(map[string]*Spot)
		overflowLimit := make(map[VehicleType]int)
		for value, count := range spotsPerFloor {
			for j := 0; j < count; j++ {
				spotID := fmt.Sprintf("F%d-%s-%d", i, value, j)
				newSpot := &Spot{id: spotID, spotType: value}
				spots[newSpot.id] = newSpot
			}
			overflowLimit[value] = count / 3
		}
		newFloors = append(newFloors, &Floor{spots: spots, overflowLimit: overflowLimit, overflowUsed: make(map[VehicleType]int)})
	}

	return &Parking{
		floors:       newFloors,
		activePlates: make(map[string]*Vehicle),
		tickets:      make(map[int64]*Ticket),
		nextTicketID: 1,
	}
}

func (p *Parking) Park(plate string, vType VehicleType) (*Ticket, error) {
	if plate == "" || !isValid(vType) {
		return nil, fmt.Errorf("Please check the values")
	}

	p.mu.Lock()
	if _, exists := p.activePlates[plate]; exists {
		p.mu.Unlock()
		return nil, ErrDuplicatePlate
	}

	vehicle := &Vehicle{Plate: plate, Type: vType}
	p.activePlates[plate] = vehicle
	p.mu.Unlock()

	for _, floor := range p.floors {
		floor.mu.Lock()
		for _, spot := range floor.spots {
			if spot.Vehicle == nil && spot.spotType == vType {
				spot.Vehicle = vehicle

				p.mu.Lock()
				newTicket := &Ticket{
					ID:        p.nextTicketID,
					Plate:     plate,
					SpotID:    spot.id,
					Floor:     floor,
					EntryTime: time.Now(),
				}

				p.nextTicketID++
				p.tickets[newTicket.ID] = newTicket
				p.mu.Unlock()
				floor.mu.Unlock()
				return newTicket, nil
			}
		}
		floor.mu.Unlock()
	}

	//For overflow check if it is not the largest type
	if vType == Truck {
		p.mu.Lock()
		delete(p.activePlates, plate)
		p.mu.Unlock()
		return nil, ErrParkingFull
	}

	searchType := Car
	if vType == Car {
		searchType = Truck
	}

	//Second Pass to check for overflow
	for _, floor := range p.floors {
		floor.mu.Lock()
		for _, spot := range floor.spots {
			if spot.Vehicle == nil && spot.spotType == searchType && floor.overflowLimit[searchType] > floor.overflowUsed[searchType] {
				spot.Vehicle = vehicle

				p.mu.Lock()
				newTicket := &Ticket{
					ID:        p.nextTicketID,
					Plate:     plate,
					SpotID:    spot.id,
					Floor:     floor,
					EntryTime: time.Now(),
				}

				p.nextTicketID++
				p.tickets[newTicket.ID] = newTicket
				floor.overflowUsed[searchType]++
				p.mu.Unlock()
				floor.mu.Unlock()
				return newTicket, nil
			}
		}
		floor.mu.Unlock()
	}

	p.mu.Lock()
	delete(p.activePlates, plate)
	p.mu.Unlock()
	return nil, ErrParkingFull
}

func (p *Parking) Unpark(ticketID int64, exitTime time.Time) (*Receipt, error) {
	p.mu.Lock()

	if ticket, exists := p.tickets[ticketID]; exists {
		if ticket.EntryTime.After(exitTime) {
			p.mu.Unlock()
			return nil, ErrInvalidTicket
		}
		delete(p.tickets, ticketID)
		delete(p.activePlates, ticket.Plate)
		p.mu.Unlock()

		ticket.Floor.mu.Lock()
		defer ticket.Floor.mu.Unlock()
		price, duration := calculatePrice(ticket.EntryTime, exitTime)

		spot := ticket.Floor.spots[ticket.SpotID]
		if spot.spotType != spot.Vehicle.Type {
			ticket.Floor.overflowUsed[spot.spotType]--
		}
		spot.Vehicle = nil
		receipt := &Receipt{
			TicketID:  ticketID,
			Plate:     ticket.Plate,
			EntryTime: ticket.EntryTime,
			ExitTime:  exitTime,
			Duration:  duration,
			Amount:    price,
		}

		return receipt, nil
	} else {
		p.mu.Unlock()
		return nil, ErrInvalidTicket
	}
}

func (p *Parking) Availability() []map[VehicleType]int {

	floorMap := make([]map[VehicleType]int, len(p.floors))

	for idx, floor := range p.floors {
		floor.mu.Lock()
		floorMap[idx] = make(map[VehicleType]int)

		for _, spot := range floor.spots {
			if spot.Vehicle == nil {
				floorMap[idx][spot.spotType]++
			}
		}
		floor.mu.Unlock()
	}
	return floorMap
}

// Check if vehicle type is valid
func isValid(vType VehicleType) bool {
	switch vType {
	case TwoWheeler:
		return true
	case Truck:
		return true
	case Car:
		return true
	default:
		return false
	}
}

func calculatePrice(entryTime time.Time, exitTime time.Time) (int, time.Duration) {
	duration := exitTime.Sub(entryTime)
	hours := int(math.Ceil(duration.Hours()))
	price := 0
	days := hours / 24
	rem := hours % 24
	price += days * 30
	if rem == 0 {
		return price, duration
	}
	if rem <= 6 && rem > 0 {
		price += 15
	} else if rem <= 12 {
		price += 25
	} else {
		price += 30
	}

	return price, duration
}
