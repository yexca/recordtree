package cli

import (
	"fmt"
	"math"
	"net"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/httpapi"
)

const (
	defaultHost = "127.0.0.1"
	defaultPort = 7647
)

func (p *Program) serveCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "serve",
		Short: "Serve the WebUI until Ctrl+C.",
		Long: "Serve the WebUI until Ctrl+C, which also stops running downloads. They can be resumed later.\n\n" +
			"The WebUI has no login: whoever can reach the address controls RecordTree and its MEGA account.",
		Args: cobra.NoArgs,
	}
	host := command.Flags().String("host", defaultHost, "`Address` to listen on")
	port := integerFlag(command.Flags(), "port", defaultPort, "Port to listen on; 0 picks a free one")
	command.RunE = func(command *cobra.Command, _ []string) error {
		if *port < 0 || *port > math.MaxUint16 {
			return &domain.ValidationError{Message: fmt.Sprintf("The port must be from 0 to %d.", math.MaxUint16)}
		}
		listener, err := net.Listen("tcp", net.JoinHostPort(*host, strconv.FormatInt(*port, 10)))
		if err != nil {
			return err
		}
		if p.WebUI == nil {
			fmt.Fprintln(p.Stderr, "This build has no WebUI and serves only its API.")
		}
		fmt.Fprintf(p.Stdout, "RecordTree is running on %s (press Ctrl+C to stop)\n", address(listener.Addr()))
		return httpapi.Serve(command.Context(), p.app, listener, p.WebUI)
	}
	return command
}

// address returns the URL that a browser on this computer can open.
func address(listening net.Addr) string {
	host, port, err := net.SplitHostPort(listening.String())
	if err != nil {
		return listening.String()
	}
	if net.ParseIP(host).IsUnspecified() {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}
