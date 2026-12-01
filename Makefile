.PHONY: init up test crash-demo
init:
	sh scripts/init.sh
up: init
	docker compose up -d --build
test:
	sh scripts/tests.sh
crash-demo:
	sh scripts/tests.sh '^TestWorker(Crash|Subprocess)$$'
