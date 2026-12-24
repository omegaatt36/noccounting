package bot

import (
	"sync"
	"time"

	tele "gopkg.in/telebot.v4"

	"github.com/omegaatt36/noccounting/domain"
)

type ConversationStep int

const (
	StepNone ConversationStep = iota
	StepEditSelect
	StepEditField
	StepEditValue
	// StepReceiptValue waits for a typed value for a receipt that is not filed yet.
	StepReceiptValue
)

type ConversationState struct {
	Step      ConversationStep
	StartedAt time.Time

	// Trip is fixed when the flow starts: it files there even if the person switches trip midway.
	Trip domain.Trip

	EditingExpense *domain.Expense
	EditField      string
	// TypedName is a line typed as the new name that reads as an expense of its
	// own, held until the person says which it is.
	TypedName string

	// ReceiptID names the pending receipt a typed value belongs to, and
	// ReceiptCard the message that shows it, which is redrawn once the value is in.
	ReceiptID   string
	ReceiptCard *tele.Message
}

const defaultConversationTTL = 15 * time.Minute

type ConversationManager struct {
	states sync.Map
	ttl    time.Duration
}

func NewConversationManager() *ConversationManager {
	return NewConversationManagerWithTTL(defaultConversationTTL)
}

func NewConversationManagerWithTTL(ttl time.Duration) *ConversationManager {
	return &ConversationManager{ttl: ttl}
}

func (m *ConversationManager) GetState(userID int64) *ConversationState {
	val, ok := m.states.Load(userID)
	if !ok {
		return nil
	}
	state := val.(*ConversationState)
	if m.ttl > 0 && time.Since(state.StartedAt) > m.ttl {
		m.states.Delete(userID)
		return nil
	}
	return state
}

func (m *ConversationManager) SetState(userID int64, state *ConversationState) {
	if state != nil && state.StartedAt.IsZero() {
		state.StartedAt = time.Now()
	}
	m.states.Store(userID, state)
}

func (m *ConversationManager) ClearState(userID int64) {
	m.states.Delete(userID)
}

// Take claims a person's conversation for a step that must run once: of two simultaneous taps only one gets the state.
func (m *ConversationManager) Take(userID int64, ok func(*ConversationState) bool) *ConversationState {
	val, loaded := m.states.Load(userID)
	if !loaded {
		return nil
	}
	state := val.(*ConversationState)
	if (m.ttl > 0 && time.Since(state.StartedAt) > m.ttl) || !ok(state) {
		return nil
	}
	if !m.states.CompareAndDelete(userID, val) {
		return nil
	}
	return state
}

func (m *ConversationManager) StartEditFlow(userID int64, trip domain.Trip, expense *domain.Expense) *ConversationState {
	state := &ConversationState{
		Step:           StepEditField,
		StartedAt:      time.Now(),
		Trip:           trip,
		EditingExpense: expense,
	}
	m.SetState(userID, state)
	return state
}
