package rpc

import (
	"sync"
	"testing"
)

func TestLifecycleConnectionAbandonConcurrent(t *testing.T) {
	connection := &Connection{}
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for i := 0; i < 1000; i++ {
			connection.setAbandon(true)
			connection.setAbandon(false)
		}
	}()
	go func() {
		defer workers.Done()
		for i := 0; i < 1000; i++ {
			_ = connection.getAbandon()
		}
	}()
	workers.Wait()
}
