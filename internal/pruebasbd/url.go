package pruebasbd

import "os"

func testingURL() string { return os.Getenv("GOETT_TEST_DB_URL") }
