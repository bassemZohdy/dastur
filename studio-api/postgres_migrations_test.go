package studio

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// shippedMigrations are the SHA-256 of the migrations as they were at commit
// 9eedeb7, in order. A deployed database has run them and migrate() goes on
// from its count, so none may be edited, removed or moved; a change to the
// schema is a new migration at the end of the list.
var shippedMigrations = []string{
	"c58c32f02b8d977ba905f2c0df0d359622d7c8e63470cf501b731a2c58ad184d",
	"149234aeb65147481325ebe633262cd4489546ec40dd86398d800bc0f7428138",
	"5ac8816fb5d4a03c2d2cbc264aa98f453be90ec3d66fdbd60bcfb880147c4331",
	"7376eed6d5bb7001182509afc50096b7da6b32335141060cf923bfdfca830492",
	"c8290f4581f38ef1a09d9df438d1730405dbb6065e6b5f192fd4b791353b1e3a",
	"8df76156350846bbd67069dd88bf7487533ad88ae7b88130b8ff7112b6f589b2",
	"465859c8bbc098f901c4cd3aa3468d3fd48bd9897db9066c6a7c03b7c2e1113d",
	"1dcc2abf19764631584f9da257610e5c3704179a848e38e4c88a151d6bd362d7",
	"4b6d8031b510db68202e67f6d1d7e9f5e7600d545967c74aac63bda4938aa16d",
	"7640fe816c6d95230fa134d4a574831390556c3ac2efaf7bc9a9f595bd2da1ad",
	"76c1a0c5c724421396eb487d0741a5b81da1c72750af09b761886367fc5b24a9",
	"6242328abe52735637fc69d9ae60d5bd50d3ecc9e5df6fc0534f410fb0bd8848",
	"95b446099345f1f1e23f5f7f982975eae434c3241724137452dd19b6b6f18b9a",
	"b45901f8e48296159a8a14ef6c9a3f7495ae79909ef47cba92b49bf8444c6908",
	"7dae9277393bee4e89cb1d93ca7f7888e92f296ea8b3b2f8368893dc79885acd",
	// Added after 9eedeb7 and on main since: the models column of the
	// fleet, the author of a model version, and the fleet key (FEAT-025).
	"c306d681f5d46bf130b1dc77d744e10da91f25458e007267f0af656e0f480e01",
	"217b58941627d77008db42a35acfae4798e5cad8a642769ed8b6652f3391292f",
	"df7ee1a9afcbb69dd500715056cb265a6d684e35b7f41ed170337d7f078788e9",
}

func TestShippedMigrationsAreNeverChanged(t *testing.T) {
	if len(migrations) < len(shippedMigrations) {
		t.Fatalf("%d migrations, %d have shipped", len(migrations), len(shippedMigrations))
	}
	for i, want := range shippedMigrations {
		sum := sha256.Sum256([]byte(migrations[i]))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("migration %d is not the one that shipped (edited or moved); add a new one at the end instead", i+1)
		}
	}
}
