// trickcast-remote runs only the TV remote and prints where its page is, for
// trying it without the rest of TrickCast.
package main

import (
	"fmt"
	"os"

	"doubletake/tvremote"
)

type light struct{}

func (light) Transmit(frequency int, pattern string) error {
	fmt.Println("infrared", frequency, pattern)
	return nil
}

func main() {
	folder, err := os.MkdirTemp("", "trickcast-remote")
	if len(os.Args) > 1 {
		folder, err = os.Args[1], os.MkdirAll(os.Args[1], 0o700)
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	remote, err := tvremote.Start(folder, "TrickCast test", light{})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println(remote.Address)
	select {}
}
