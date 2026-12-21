// Command ezgh-pod-identity-agent is the pod identity add-on's node agent: a host-network
// DaemonSet or single-Pod guest service answering GET http://169.254.170.23/v1/credentials.
// The VPC CNI holds the address on the dummy link ezgh-pia. The agent only binds it.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ezgamehost/ezgh-pod-identity/internal/cloud/podidentity/agent"
	"github.com/ezgamehost/ezgh-pod-identity/internal/kit/httpapi"
	"github.com/ezgamehost/ezgh-pod-identity/internal/kit/logging"
)

const addr = agent.Address + ":80"

func main() {
	log := logging.New(os.Stdout, "ezgh-pod-identity-agent", os.Getenv("APP_ENV") == "local")
	pia, err := configure(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Error(err.Error())
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := serve(ctx, addr, pia, log); err != nil {
		log.Error("serving failed", "error", err.Error())
		os.Exit(1)
	}
}

func configure(args []string) (*agent.Agent, error) {
	fs := flag.NewFlagSet("ezgh-pod-identity-agent", flag.ContinueOnError)
	api := fs.String("api", "https://kubernetes-api.ezghcloud.com", "kubernetes-api's base URL")
	org := fs.String("org", "", "the cluster's organization")
	project := fs.String("project", "", "the cluster's project")
	cluster := fs.String("cluster", "", "the cluster (kcl_…)")
	podIP := fs.String("guest-pod-ipv4", "", "single-Pod guest only: preallocated Pod IPv4")
	podUID := fs.String("guest-pod-uid", "", "single-Pod guest only: bound Pod UID")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 || *org == "" || *project == "" || *cluster == "" {
		return nil, errors.New("expected -org, -project and -cluster with no positional arguments")
	}
	pia := &agent.Agent{API: *api, Org: *org, Project: *project, Cluster: *cluster, HTTP: &http.Client{Timeout: 10 * time.Second}}
	// Supplying either flag, even with an empty value, requires a valid binding.
	var guest bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "guest-pod-ipv4" || f.Name == "guest-pod-uid" {
			guest = true
		}
	})
	if guest {
		u, err := url.Parse(*api)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("guest mode requires an HTTPS origin for -api")
		}
		if err := pia.BindGuest(*podIP, *podUID); err != nil {
			return nil, err
		}
	}
	return pia, nil
}

// serve binds addr, retrying until the CNI has put the address on the node, then serves h until ctx
// is done and drains requests in flight.
func serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) error {
	ln, err := listen(ctx, addr, log)
	if err != nil {
		return nil // ctx done before the address appeared
	}
	mux := http.NewServeMux()
	mux.Handle(agent.CredentialsPath, h) // gives the access line its route
	srv := &http.Server{Handler: httpapi.AccessLog(log, mux), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second}
	go func() {
		<-ctx.Done()
		drain, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(drain)
	}()
	log.Info("listening", "addr", addr)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// listen retries with backoff (1 s doubling to 30 s) instead of exiting into a crash loop while
// the address isn't on the node yet.
func listen(ctx context.Context, addr string, log *slog.Logger) (net.Listener, error) {
	var lc net.ListenConfig
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) {
		ln, err := lc.Listen(ctx, "tcp4", addr)
		if err == nil {
			return ln, nil
		}
		log.Warn("can't listen yet, retrying", "addr", addr, "error", err.Error(), "retrySeconds", wait.Seconds())
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}
