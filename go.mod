module github.com/dernate/gopcxmlda

go 1.22

require github.com/joho/godotenv v1.5.1

// Security vulnerabilities (GHSA-5jfg-rjvj-f8p9), fixed in v1.3.1. Use the latest version.
retract [v1.0.0, v1.3.0]
