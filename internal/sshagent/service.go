package sshagent

import (
	"errors"
	"net"
	"os"
	"sync"

	"golang.org/x/crypto/ssh/agent"
)

type Service struct {
	mu        sync.Mutex
	listener  net.Listener
	address   string
	dir       string
	closed    chan struct{}
	done      chan struct{}
	closeDone chan struct{}
	closeErr  error
	stop      func()
	clients   map[net.Conn]struct{}
	requests  sync.WaitGroup
}

func Start(broker agent.ExtendedAgent) (*Service, error) {
	listener, address, dir, err := listen()
	if err != nil {
		return nil, err
	}
	service := &Service{listener: listener, address: address, dir: dir, closed: make(chan struct{}), done: make(chan struct{}), closeDone: make(chan struct{}), clients: make(map[net.Conn]struct{})}
	if cancellable, ok := broker.(interface{ Close() }); ok {
		service.stop = cancellable.Close
	}
	go service.serve(broker)
	return service, nil
}

func (service *Service) Address() string {
	return service.address
}

func (service *Service) Close() error {
	service.mu.Lock()
	select {
	case <-service.closed:
		closeDone := service.closeDone
		service.mu.Unlock()
		<-closeDone
		return service.closeErr
	default:
		close(service.closed)
	}
	stop := service.stop
	listener := service.listener
	clients := make([]net.Conn, 0, len(service.clients))
	for client := range service.clients {
		clients = append(clients, client)
	}
	service.mu.Unlock()
	if stop != nil {
		stop()
	}
	err := listener.Close()
	for _, client := range clients {
		_ = client.Close()
	}
	<-service.done
	service.requests.Wait()
	if service.dir != "" {
		if removeErr := os.RemoveAll(service.dir); err == nil {
			err = removeErr
		}
	}
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	service.mu.Lock()
	service.closeErr = err
	close(service.closeDone)
	service.mu.Unlock()
	return err
}

func (service *Service) serve(broker agent.ExtendedAgent) {
	defer close(service.done)
	for {
		connection, err := service.listener.Accept()
		if err != nil {
			return
		}
		service.mu.Lock()
		select {
		case <-service.closed:
			service.mu.Unlock()
			_ = connection.Close()
			return
		default:
		}
		service.clients[connection] = struct{}{}
		service.requests.Add(1)
		service.mu.Unlock()
		go func() {
			defer service.requests.Done()
			defer connection.Close()
			defer func() {
				service.mu.Lock()
				delete(service.clients, connection)
				service.mu.Unlock()
			}()
			_ = agent.ServeAgent(broker, connection)
		}()
	}
}
