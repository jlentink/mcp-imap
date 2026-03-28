default: build

build:
    go build -o ./dist/mcp-imap .

tidy:
    go mod tidy

run-stdio: build
    ./dist/mcp-imap --transport stdio

run-http: build
    ./dist/mcp-imap --transport http --port 8080

ui: build
    ./dist/mcp-imap --ui --ui-port 3456

install: build
  sudo cp dist/mcp-imap /usr/local/bin/
