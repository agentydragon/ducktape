// Command examples writes sample provider requests for HA's Python validators.
package main

import (
	"encoding/json"
	"os"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
)

func main() {
	messages := []any{
		haws.CreateLongLivedAccessToken{ClientName: "example", Lifespan: 30}.Message(1),
		haws.UpdateUser{UserID: "reader", LocalOnly: new(false), GroupIDs: &[]string{}}.Message(2),
		haws.UpdateUser{UserID: "reader", GroupIDs: &[]string{"system-read-only"}}.Message(3),
	}
	if err := json.NewEncoder(os.Stdout).Encode(messages); err != nil {
		panic(err)
	}
}
