package mywant

import (
	"fmt"
	"time"
)

// QueueOperation queues an operation for processing by reconcile loop (non-blocking with default case)
// Returns error if channel is full
func (cb *ChainBuilder) QueueOperation(op *WantOperation) error {
	if op == nil {
		return fmt.Errorf("operation cannot be nil")
	}
	select {
	case cb.operationChan <- op:
		return nil
	default:
		return fmt.Errorf("operation queue full (buffer size: 20)")
	}
}

// QueueWantAdd queues a want addition operation
func (cb *ChainBuilder) QueueWantAdd(wants []*Want) error {
	if len(wants) == 0 {
		return fmt.Errorf("wants list cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "add",
		EntityType: "want",
		Wants:      wants,
	})
}

// QueueWantDelete queues a want deletion operation
func (cb *ChainBuilder) QueueWantDelete(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "delete",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantSuspend queues a want suspension operation
func (cb *ChainBuilder) QueueWantSuspend(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "suspend",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantResume queues a want resume operation
func (cb *ChainBuilder) QueueWantResume(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "resume",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantStop queues a want stop operation
func (cb *ChainBuilder) QueueWantStop(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "stop",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantStart queues a want start operation
func (cb *ChainBuilder) QueueWantStart(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "start",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantRestart queues an atomic restart operation.
// For running wants: sends ControlTriggerRestart to the existing goroutine.
// For terminated/idle wants: sets status to Idle and triggers reconciliation.
// This avoids the race condition of QueueWantStop+QueueWantStart across different channels.
func (cb *ChainBuilder) QueueWantRestart(ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("want IDs cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "restart",
		EntityType: "want",
		IDs:        ids,
	})
}

// QueueWantAddLabel queues a label addition operation
func (cb *ChainBuilder) QueueWantAddLabel(wantID, key, value string) error {
	if wantID == "" || key == "" {
		return fmt.Errorf("want ID and label key cannot be empty")
	}
	cb.AddLabelToRegistry(key, value)
	return cb.QueueOperation(&WantOperation{
		Type:       "addLabel",
		EntityType: "want",
		IDs:        []string{wantID},
		Data: map[string]any{
			"key":   key,
			"value": value,
		},
	})
}

// QueueWantSetAnnotation queues setting one of a want's annotations (value
// "": removing it).
func (cb *ChainBuilder) QueueWantSetAnnotation(wantID, key, value string) error {
	if wantID == "" || key == "" {
		return fmt.Errorf("want ID and annotation key cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "setAnnotation",
		EntityType: "want",
		IDs:        []string{wantID},
		Data:       map[string]any{"key": key, "value": value},
	})
}

// QueueWantRemoveLabel queues a label removal operation
func (cb *ChainBuilder) QueueWantRemoveLabel(wantID, key string) error {
	if wantID == "" || key == "" {
		return fmt.Errorf("want ID and label key cannot be empty")
	}
	return cb.QueueOperation(&WantOperation{
		Type:       "removeLabel",
		EntityType: "want",
		IDs:        []string{wantID},
		Data: map[string]any{
			"key": key,
		},
	})
}

// processWantOperation processes a queued want operation (suspend, resume, stop, start, labels, etc.)
func (cb *ChainBuilder) processWantOperation(op *WantOperation) {
	if op == nil {
		return
	}

	// Helper function to send error back to callback channel non-blocking
	sendError := func(err error) {
		if op.Callback != nil {
			select {
			case op.Callback <- err:
			default:
				// Channel full or closed, silently drop (non-blocking)
			}
		}
	}

	switch op.Type {
	case "add":
		// Add new wants
		if len(op.Wants) > 0 {
			cb.reconcileMutex.Lock()
			for _, want := range op.Wants {
				cb.config = append(cb.config, want)
			}
			cb.reconcileMutex.Unlock()
			// Trigger reconciliation to connect and start new wants
			cb.reconcileWants()
		}

	case "delete":
		// Delete wants
		if len(op.IDs) > 0 {
			// One persist for the whole batch, not one per want.
			deletedCount := cb.DeleteWantsByIDs(op.IDs)
			if deletedCount > 0 {
				// Trigger reconciliation after deletion
				cb.reconcileWants()
			}
		}

	case "suspend":
		// Suspend wants
		for _, wantID := range op.IDs {
			if err := cb.SuspendWant(wantID); err != nil {
				sendError(err)
				return
			}
		}

	case "resume":
		// Resume wants
		for _, wantID := range op.IDs {
			if err := cb.ResumeWant(wantID); err != nil {
				sendError(err)
				return
			}
		}

	case "stop":
		// Stop wants
		for _, wantID := range op.IDs {
			if err := cb.StopWant(wantID); err != nil {
				sendError(err)
				return
			}
		}

	case "start":
		// Start/restart wants
		for _, wantID := range op.IDs {
			if err := cb.RestartWant(wantID); err != nil {
				sendError(err)
				return
			}
		}

	case "restart":
		// Atomic restart: send ControlTriggerRestart to running goroutine, or RestartWant for terminated/idle.
		for _, wantID := range op.IDs {
			cb.wantsMu.RLock()
			runtime, exists := cb.wants[wantID]
			cb.wantsMu.RUnlock()
			if !exists || runtime == nil {
				sendError(fmt.Errorf("want %s not found", wantID))
				return
			}
			if runtime.want.goroutineActive.Load() {
				cmd := &ControlCommand{Trigger: ControlTriggerRestart, WantID: wantID, Reason: "Restarted via API"}
				if err := runtime.want.SendControlCommand(cmd); err != nil {
					// Goroutine may have just exited; fall back to RestartWant
					if err2 := cb.RestartWant(wantID); err2 != nil {
						sendError(err2)
						return
					}
				}
			} else {
				if err := cb.RestartWant(wantID); err != nil {
					sendError(err)
					return
				}
			}
		}

	case "addLabel":
		// Add label to want
		if len(op.IDs) > 0 && op.Data != nil {
			wantID := op.IDs[0]
			key, keyOk := op.Data["key"].(string)
			value, valueOk := op.Data["value"].(string)

			if !keyOk || !valueOk {
				sendError(fmt.Errorf("label key and value must be strings"))
				return
			}

			if want, _, found := cb.FindWantByID(wantID); found && want != nil {
				// UpdatedAt inside the same lock: it is Metadata too, and was
				// being written after the unlock.
				want.UpdateLabels(func(m map[string]string) {
					m[key] = value
					want.Metadata.UpdatedAt = time.Now().Unix()
				})
				if key == ArchivedLabel {
					cb.reconcileWants()
				}
			} else {
				sendError(fmt.Errorf("want with ID %s not found", wantID))
				return
			}
		}

	case "removeLabel":
		// Remove label from want
		if len(op.IDs) > 0 && op.Data != nil {
			wantID := op.IDs[0]
			key, keyOk := op.Data["key"].(string)

			if !keyOk {
				sendError(fmt.Errorf("label key must be a string"))
				return
			}

			if want, _, found := cb.FindWantByID(wantID); found && want != nil {
				want.UpdateLabels(func(m map[string]string) {
					delete(m, key)
					want.Metadata.UpdatedAt = time.Now().Unix()
				})
				if key == ArchivedLabel {
					cb.reconcileWants()
				}
			} else {
				sendError(fmt.Errorf("want with ID %s not found", wantID))
				return
			}
		}

	case "setAnnotation":
		if len(op.IDs) > 0 && op.Data != nil {
			key, _ := op.Data["key"].(string)
			value, _ := op.Data["value"].(string)
			want, _, found := cb.FindWantByID(op.IDs[0])
			if !found || want == nil {
				sendError(fmt.Errorf("want with ID %s not found", op.IDs[0]))
				return
			}
			want.UpdateAnnotations(func(m map[string]string) {
				if value == "" {
					delete(m, key)
				} else {
					m[key] = value
				}
				want.Metadata.UpdatedAt = time.Now().Unix()
			})
		}

	default:
		sendError(fmt.Errorf("unknown operation type: %s", op.Type))
	}

	// Send success (nil error) to callback
	sendError(nil)
}
