// Command examples writes sample provider requests for HA's Python validators.
package main

import (
	"encoding/json"
	"os"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/internal/haws"
)

func main() {
	messages := []any{
		haws.Authenticate{AccessToken: "example"}.Message(),
		haws.CurrentUser{}.Message(1),
		haws.ListRefreshTokens{}.Message(2),
		haws.CreateLongLivedAccessToken{ClientName: "example", Lifespan: 30}.Message(3),
		haws.DeleteRefreshToken{RefreshTokenID: "example"}.Message(4),
		haws.ListUsers{}.Message(5),
		haws.CreateUser{Name: "reader"}.Message(6),
		haws.UpdateUser{UserID: "reader", LocalOnly: new(false), GroupIDs: &[]string{}}.Message(7),
		haws.CreateLogin{UserID: "reader", Username: "reader", Password: "example"}.Message(8),
		haws.ChangePassword{UserID: "reader", Password: "example"}.Message(9),
		haws.GetHTTPConfig{}.Message(10),
		haws.ConfigureHTTP{Config: map[string]any{"server_port": 8124}}.Message(11),
		haws.PromoteHTTP{}.Message(12),
		haws.GetConfig{}.Message(13),
		haws.UpdateCore{Latitude: new(0.0), Longitude: new(0.0)}.Message(14),
	}
	if err := json.NewEncoder(os.Stdout).Encode(messages); err != nil {
		panic(err)
	}
}
