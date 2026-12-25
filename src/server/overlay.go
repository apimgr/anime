package server

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/apimgr/anime/src/config"
	i2pmanager "github.com/apimgr/anime/src/i2p"
	tormanager "github.com/apimgr/anime/src/tor"
)

type overlayNetworkContextKey struct{}
type torCircuitIDContextKey struct{}

// StartOverlayListeners starts the server-owned Tor and I2P services and serves
// each manager's independent loopback listener with the application's router.
func (s *Server) StartOverlayListeners(cfg *config.Config, configDir, dataDir, logsDir string) error {
	if cfg == nil {
		return fmt.Errorf("overlay configuration is required")
	}
	s.overlayMu.Lock()
	if s.overlayCancel != nil {
		s.overlayMu.Unlock()
		return nil
	}
	s.overlayCtx, s.overlayCancel = context.WithCancel(context.Background())
	s.overlayServers = make(map[*http.Server]struct{})
	torCtx, i2pCtx := s.overlayCtx, s.overlayCtx
	s.torManager = tormanager.NewManager(torCtx, cfg.Tor, tormanager.Paths{Config: configDir, Data: dataDir, Logs: logsDir})
	s.i2pManager = i2pmanager.NewManager(i2pCtx, cfg.I2P, i2pmanager.Paths{Config: configDir, Data: dataDir, Logs: logsDir})
	torManager, i2pManager := s.torManager, s.i2pManager
	s.overlayMu.Unlock()
	go s.watchOverlayListeners(s.overlayCtx, "tor", torManager.BackendChanges())
	go s.watchOverlayListeners(s.overlayCtx, "i2p", i2pManager.BackendChanges())
	if err := torManager.Start(); err != nil {
		_ = s.CloseOverlayListeners()
		return fmt.Errorf("start Tor manager: %w", err)
	}
	if status := torManager.Status(); status.Running {
		if err := s.SendOperatorEvent("tor_ready", "INFO", "Tor hidden service is ready", "tor_ready:"+status.Hostname, map[string]string{"hostname": status.Hostname}); err != nil {
			log.Printf("Tor ready notification failed: %v", err)
		}
	}
	if err := i2pManager.Start(); err != nil {
		_ = s.CloseOverlayListeners()
		return fmt.Errorf("start I2P manager: %w", err)
	}
	return nil
}

// ReloadOverlayListeners restarts server-owned overlay backends after a live
// overlay setting change; Tor restart-required settings are preserved upstream.
func (s *Server) ReloadOverlayListeners(cfg *config.Config, configDir, dataDir, logsDir string) error {
	if err := s.CloseOverlayListeners(); err != nil {
		return fmt.Errorf("stop previous overlay services: %w", err)
	}
	return s.StartOverlayListeners(cfg, configDir, dataDir, logsDir)
}

func (s *Server) watchOverlayListeners(ctx context.Context, name string, updates <-chan net.Listener) {
	for {
		select {
		case <-ctx.Done():
			return
		case listener, ok := <-updates:
			if !ok {
				return
			}
			if listener == nil {
				continue
			}
			server := &http.Server{Addr: listener.Addr().String(), Handler: s, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: maxHeaderSize, ConnState: s.trackConnection, ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
				ctx = context.WithValue(ctx, overlayNetworkContextKey{}, name)
				if name == "tor" {
					if circuitID, ok := torCircuitIDFromAddress(conn.RemoteAddr()); ok {
						ctx = context.WithValue(ctx, torCircuitIDContextKey{}, circuitID)
					}
				}
				return ctx
			}}
			s.overlayMu.Lock()
			if s.overlayCtx.Err() != nil {
				s.overlayMu.Unlock()
				_ = listener.Close()
				return
			}
			s.overlayServers[server] = struct{}{}
			s.overlayMu.Unlock()
			go func() {
				err := server.Serve(listener)
				if err != nil && err != http.ErrServerClosed {
					s.logOverlayError(name, err)
				}
				s.overlayMu.Lock()
				delete(s.overlayServers, server)
				s.overlayMu.Unlock()
			}()
		}
	}
}

func torCircuitIDFromAddress(address net.Addr) (string, bool) {
	tcpAddress, ok := address.(*net.TCPAddr)
	if !ok || tcpAddress.IP == nil {
		return "", false
	}
	ip := tcpAddress.IP.To16()
	if ip == nil || tcpAddress.IP.To4() != nil {
		return "", false
	}
	circuitID := binary.BigEndian.Uint32(ip[12:16])
	return strconv.FormatUint(uint64(circuitID), 10), true
}

func (s *Server) logOverlayError(name string, err error) {
	if err != nil {
		log.Printf("WARN: %s listener stopped: %v", name, err)
	}
}

// CloseOverlayListeners closes both overlay managers and every HTTP server
// bound to their transient backend listeners.
func (s *Server) CloseOverlayListeners() error {
	s.overlayMu.Lock()
	cancel := s.overlayCancel
	torManager, i2pManager := s.torManager, s.i2pManager
	servers := make([]*http.Server, 0, len(s.overlayServers))
	for server := range s.overlayServers {
		servers = append(servers, server)
	}
	s.overlayCancel = nil
	s.overlayMu.Unlock()
	if cancel != nil {
		cancel()
	}
	var first error
	if torManager != nil {
		if err := torManager.Close(); err != nil {
			first = err
		}
	}
	if i2pManager != nil {
		if err := i2pManager.Close(); err != nil && first == nil {
			first = err
		}
	}
	for _, server := range servers {
		if err := server.Close(); err != nil && err != http.ErrServerClosed && first == nil {
			first = err
		}
	}
	return first
}

// OverlayStatuses returns normalized Tor and I2P state for health responses.
func (s *Server) OverlayStatuses() (tormanager.Status, i2pmanager.Status) {
	s.overlayMu.Lock()
	torManager, i2pManager := s.torManager, s.i2pManager
	s.overlayMu.Unlock()
	var torStatus tormanager.Status
	var i2pStatus i2pmanager.Status
	if torManager != nil {
		torStatus = torManager.Status()
	}
	if i2pManager != nil {
		i2pStatus = i2pManager.Status()
	}
	return torStatus, i2pStatus
}

func (s *Server) overlayHealth() (bool, bool, string, string, i2pmanager.Status) {
	torStatus, i2pStatus := s.OverlayStatuses()
	if torStatus.State == "" {
		enabled, running, state, hostname := torHealth()
		torStatus = tormanager.Status{Enabled: enabled, Running: running, State: state, Hostname: hostname}
	}
	torEnabled := torStatus.Enabled
	i2pEnabled := i2pStatus.Enabled
	if s.cfg != nil {
		torEnabled = bool(s.cfg.Tor.Enabled)
		i2pEnabled = bool(s.cfg.I2P.Enabled)
	}
	torStatus.Enabled = torEnabled
	i2pStatus.Enabled = i2pEnabled
	return torEnabled, torStatus.Running, torStatus.State, torStatus.Hostname, i2pStatus
}

// CheckTorHealth restarts the managed Tor process when its monitor reports it unhealthy.
func (s *Server) CheckTorHealth() error {
	return s.CheckTorHealthContext(context.Background())
}

// CheckTorHealthContext restarts the managed Tor process within ctx.
func (s *Server) CheckTorHealthContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.overlayMu.Lock()
	manager := s.torManager
	s.overlayMu.Unlock()
	if manager == nil {
		return fmt.Errorf("tor manager is not initialized")
	}
	if status := manager.Status(); status.Running && status.State == "healthy" {
		return nil
	}
	return manager.RestartContext(ctx)
}

// CheckI2PHealth restores the managed I2P SAM session when its monitor reports it unhealthy.
func (s *Server) CheckI2PHealth() error {
	return s.CheckI2PHealthContext(context.Background())
}

// CheckI2PHealthContext restores the managed I2P session within ctx.
func (s *Server) CheckI2PHealthContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.overlayMu.Lock()
	manager := s.i2pManager
	s.overlayMu.Unlock()
	if manager == nil {
		return fmt.Errorf("I2P manager is not initialized")
	}
	if status := manager.Status(); status.Running && status.HealthStatus == "healthy" {
		return nil
	}
	return manager.RestartContext(ctx)
}
