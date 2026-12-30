package cli

import (
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

type hostAddress struct {
	ID     string `json:"id"`
	IP     string `json:"ip_address"`
	Status string `json:"status"`
}

func (h *hostRecord) addressList() string {
	if len(h.Addresses) == 0 {
		return h.IP
	}
	ips := make([]string, len(h.Addresses))
	for i, a := range h.Addresses {
		ips[i] = a.IP
	}
	return strings.Join(ips, ", ")
}

var hostsJoinCmd = &cobra.Command{
	Use: "join HOST_ID HOST_ID [HOST_ID...]", Short: "Join addresses as one device, keeping the host records",
	Args: cobra.MinimumNArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		runHostsCommand(cmd, "join hosts", func(client *APIClient, out io.Writer) error {
			if _, err := client.Post("/hosts/join", map[string][]string{"host_ids": args}); err != nil {
				return err
			}
			outln(out, "Joined addresses.")
			return nil
		})
	},
}

var hostsSeparateCmd = &cobra.Command{
	Use: "separate HOST_ID", Short: "Separate an address from its device",
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		runHostsCommand(cmd, "separate hosts", func(client *APIClient, out io.Writer) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return err
			}
			all, err := cmd.Flags().GetBool("all")
			if err != nil {
				return err
			}
			if _, err := client.Post("/hosts/"+id.String()+"/separate", map[string]bool{"all": all}); err != nil {
				return err
			}
			outln(out, "Separated addresses.")
			return nil
		})
	},
}

func init() {
	hostsSeparateCmd.Flags().Bool("all", false, "Separate all addresses on the device")
}
