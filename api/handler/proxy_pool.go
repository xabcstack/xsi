package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"sync"

	"xsi/conf"
)

type reverseProxyBufferPool struct {
	pool *sync.Pool
}

func (bp reverseProxyBufferPool) Get() []byte {
	if bp.pool == nil {
		return make([]byte, 32*1024)
	}

	buf, ok := bp.pool.Get().([]byte)
	if !ok || cap(buf) == 0 {
		return make([]byte, 32*1024)
	}

	return buf[:cap(buf)]
}

func (bp reverseProxyBufferPool) Put(buf []byte) {
	if bp.pool == nil || buf == nil {
		return
	}

	bp.pool.Put(buf[:0])
}

// ProxyPool manages ReverseProxy instances for different providers
type ProxyPool struct {
	transport *http.Transport
}

// NewProxyPool creates a new ProxyPool instance
func NewProxyPool(transport *http.Transport) *ProxyPool {
	return &ProxyPool{
		transport: transport,
	}
}

// NewProxy returns a new ReverseProxy instance
func (pp *ProxyPool) NewProxy(modifyResponse func(*http.Response) error) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:      pp.transport,
		BufferPool:     reverseProxyBufferPool{pool: &conf.BufferPool},
		ModifyResponse: modifyResponse,
		ErrorHandler:   proxyErrorHandler,
	}
}

// statusClientClosedRequest is the status of a request whose client left
// before the upstream answered. Nobody is there to read it: it is for the logs.
const statusClientClosedRequest = 499

// proxyErrorHandler ends a request the upstream never answered. ReverseProxy
// itself calls every such request a 502, which reads as an upstream fault. A
// request that was cancelled and failed for that reason alone is not one:
// settlement must neither count a model failure nor sleep the key for it,
// whatever the status lists are configured to hold.
func proxyErrorHandler(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
		if data := requestContextData(r); data != nil {
			data.ClientGone = true
		}
		w.WriteHeader(statusClientClosedRequest)
		return
	}
	log.Printf("http: proxy error: %v", err)
	w.WriteHeader(http.StatusBadGateway)
}
