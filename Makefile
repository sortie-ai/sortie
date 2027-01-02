# Makefile - build, test, and quality targets for Sortie.
#
# Run "make" or "make help" to see all targets and configurable variables.
# Requires GNU make >= 3.81.

include default.mk

##@ Building

.PHONY: build
build: ## Compile the sortie binary into the repo root
	$(GO) build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/sortie

.PHONY: clean
clean: ## Remove the binary and all coverage files
	$(RM) $(BIN) $(COVERAGE_OUT) $(COVERAGE_HTML)

.PHONY: price-table
price-table: ## Refresh the embedded model price table from upstream LiteLLM
	$(GO) run ./tools/pricetable

##@ Testing

.PHONY: test
test: ## Run tests with the race detector (PKG=./path/to/pkg  RUN=TestFoo)
	$(GO) test -race -count=1 $(if $(PKG),$(PKG),./...) $(if $(RUN),-run '$(RUN)',)

.PHONY: test-shell
test-shell: ## Run shell integration tests
	sh tests/scripts/nightly-issue.sh
	sh tests/scripts/protocol-pin.sh
	sh tests/scripts/comments.sh

.PHONY: test-coverage
test-coverage: ## Run tests with coverage and print per-package percentages
	$(GO) test -race -count=1 -covermode=atomic -coverprofile=$(COVERAGE_OUT) \
		$(if $(PKG),$(PKG),./...) \
		$(if $(RUN),-run '$(RUN)',)
	$(GO) tool cover -func=$(COVERAGE_OUT)

.PHONY: test-coverage-html
test-coverage-html: test-coverage ## Generate an HTML coverage report
	$(GO) tool cover -html=$(COVERAGE_OUT) -o $(COVERAGE_HTML)
	@printf '$(GREEN)Coverage report written to $(BOLD)$(COVERAGE_HTML)$(RESET)\n'

.PHONY: test-darwin
test-darwin: ## Run the darwin-only tests on a macOS host; fails on a skipped test or an empty selection
	@goos=$$($(GO) env GOOS); \
	if [ "$$goos" != "darwin" ]; then \
		printf '$(RED)test-darwin needs a macOS host: go env GOOS reports "%s"$(RESET)\n' "$$goos"; \
		exit 1; \
	fi; \
	tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/darwin_test.XXXXXX") && \
	trap 'rm -rf "$$tmp"' EXIT; \
	files=$$(find . \( -name '.?*' -o -path ./tools \) -prune -o -type f -name '*_darwin_test.go' -print); \
	dirs=$$(printf '%s\n' "$$files" | sed -n 's|/[^/]*$$||p' | sort -u); \
	: >"$$tmp/declared"; : >"$$tmp/missing"; : >"$$tmp/skipped"; \
	run_failed=0; runs=0; \
	for dir in $$dirs; do \
		names=$$(cat "$$dir"/*_darwin_test.go | sed -n 's/^func \(Test[A-Z0-9_][A-Za-z0-9_]*\)(.*\*testing\.T).*/\1/p' | sort -u); \
		if [ -z "$$names" ]; then continue; fi; \
		pattern=$$(printf '%s\n' $$names | paste -s -d '|' -); \
		runs=$$((runs + 1)); \
		stream="$$tmp/run$$runs.json"; \
		CGO_ENABLED=0 $(GO) test -race -count=1 -json -run "^($$pattern)\$$" "$$dir" >"$$stream" || run_failed=1; \
		for name in $$names; do \
			printf '%s\n' "$$dir $$name" >>"$$tmp/declared"; \
			grep -q "\"Action\":\"pass\".*\"Test\":\"$$name\"" "$$stream" || printf '%s\n' "$$dir $$name" >>"$$tmp/missing"; \
		done; \
		sed -n 's/.*"Action":"skip".*"Test":"\([^"]*\)".*/\1/p' "$$stream" | while read -r skipped; do \
			printf '%s\n' "$$dir $$skipped" >>"$$tmp/skipped"; \
		done; \
	done; \
	if [ ! -s "$$tmp/declared" ]; then \
		printf '$(RED)test-darwin: no top-level test declared in any *_darwin_test.go file$(RESET)\n'; \
		exit 1; \
	fi; \
	if [ -s "$$tmp/missing" ] || [ -s "$$tmp/skipped" ] || [ "$$run_failed" -ne 0 ]; then \
		printf '$(RED)test-darwin: the darwin-only tests did not all pass$(RESET)\n'; \
		if [ -s "$$tmp/missing" ]; then printf 'declared tests without a pass event:\n'; sed 's/^/  /' "$$tmp/missing"; fi; \
		if [ -s "$$tmp/skipped" ]; then printf 'skipped tests:\n'; sed 's/^/  /' "$$tmp/skipped"; fi; \
		if [ "$$run_failed" -ne 0 ]; then printf 'a go test run exited non-zero\n'; fi; \
		cat "$$tmp"/run*.json; \
		exit 1; \
	fi; \
	cat "$$tmp"/run*.json | sed -n 's/.*"Action":"pass".*"Test":"\([^"]*\)".*/\1/p'; \
	passed=$$(cat "$$tmp"/run*.json | grep -cE '"Action":"pass".*"Test":"[^"]'); \
	printf '$(GREEN)test-darwin: %s darwin-only tests executed$(RESET)\n' "$$passed"

.PHONY: ssh-lab
ssh-lab: ## Start an SSH lab and keep it running until interrupted (INSTALL='npm install -g <package>@<version>')
	SORTIE_SSHLAB_KEEP=1 SORTIE_SSHLAB_INSTALL='$(subst ','\'',$(INSTALL))' $(GO) test -count=1 -timeout 0 -v -run '^TestSSHLabKeep$$' ./internal/agent/agenttest/

.PHONY: ssh-lab-clean
ssh-lab-clean: ## Remove every SSH lab container and image from the local Docker cache
	@set -eu; \
	containers=$$(docker ps -a --filter name=sortie-sshlab- --format '{{.Names}}'); \
	for name in $$containers; do \
		case "$$name" in sortie-sshlab-*) docker rm -f "$$name" >/dev/null ;; esac; \
	done; \
	images=$$(docker images --format '{{.Repository}}:{{.Tag}}' sortie-agenttest-sshlab); \
	for image in $$images; do \
		docker rmi "$$image" >/dev/null; \
	done

##@ Quality

.PHONY: fmt
fmt: ## Format all Go source files
	$(LINTER) fmt ./...

.PHONY: vet
vet: ## Run go vet on all packages
	$(GO) vet ./...

.PHONY: lint
lint: ## Run golangci-lint for every target platform (LINT_GOOS=windows ...) and check changed comments
	@failed=''; \
	printf '$(BOLD)comments: changed files$(RESET)\n'; \
	scripts/comments.sh || failed="$$failed comments"; \
	for goos in $(LINT_GOOS); do \
		printf '$(BOLD)golangci-lint: GOOS=%s$(RESET)\n' "$$goos"; \
		GOOS=$$goos $(LINTER) run ./... || failed="$$failed $$goos"; \
	done; \
	if [ -n "$$failed" ]; then \
		printf '$(RED)findings reported for:$(RESET)$(BOLD)%s$(RESET)\n' "$$failed"; \
		exit 1; \
	fi

.PHONY: lint-no-tests
lint-no-tests: ## Fail if shipped code is reachable only from its own test
	@failed=''; \
	for goos in $(LINT_GOOS); do \
		printf '$(BOLD)golangci-lint (shipped code only): GOOS=%s$(RESET)\n' "$$goos"; \
		GOOS=$$goos $(LINTER) run --config .golangci-no-tests.yml --tests=false ./... || failed="$$failed $$goos"; \
	done; \
	if [ -n "$$failed" ]; then \
		printf '$(RED)findings reported for:$(RESET)$(BOLD)%s$(RESET)\n' "$$failed"; \
		exit 1; \
	fi

.PHONY: lint-shell
lint-shell: ## Run shellcheck on every tracked shell script
	@files=$$(git ls-files '*.sh'); \
	if [ -z "$$files" ]; then exit 0; fi; \
	printf '%s\n' "$$files"; \
	git ls-files -z '*.sh' | xargs -0 $(SHELLCHECK) -x --

.PHONY: lint-docs
lint-docs: ## Check links and anchors in every tracked Markdown file (LYCHEE_FLAGS= adds external links)
	git ls-files -z '*.md' | xargs -0 $(LYCHEE) --no-progress $(LYCHEE_FLAGS) --

.PHONY: lint-gopls
lint-gopls: ## Run gopls diagnostics, hints included, minus what .golangci.yml and //nolint suppress
	@GOPLS='$(GOPLS)' scripts/lint-gopls.sh

.PHONY: fmt-check
fmt-check: ## Show formatting drift without rewriting any file
	$(LINTER) fmt --diff ./...

.PHONY: generate-check
generate-check: ## Verify wire_gen.go matches what the generator emits, without touching the tree
	@tmp=$$(mktemp "$${TMPDIR:-/tmp}/wire_gen_check.XXXXXX") && \
	trap 'rm -f "$$tmp"' EXIT && \
	$(GO) run ./internal/agent/clientprotocol/schemagen internal/agent/clientprotocol/testdata/schema-v$(ACP_VERSION) "$$tmp" && \
	if ! cmp -s "$$tmp" internal/agent/clientprotocol/wire_gen.go; then \
		printf '$(RED)internal/agent/clientprotocol/wire_gen.go is stale$(RESET)\n'; \
		cmp "$$tmp" internal/agent/clientprotocol/wire_gen.go; \
		exit 1; \
	fi

.PHONY: openapi-compat
openapi-compat: ## Fail on an incompatible change to docs/openapi.json since the latest release tag
	@scripts/openapi-compat.sh

.PHONY: template-compat
template-compat: ## Fail on an incompatible change to docs/notification-templates.json since the latest release tag
	@$(GO) run ./tools/templatecompat

.PHONY: check
check: lint lint-no-tests lint-gopls lint-shell lint-docs test test-shell generate-check openapi-compat template-compat ui-check lint-tools lint-tools-no-tests test-tools ## Run the CI gates; shell lint covers all tracked scripts

.PHONY: tidy
tidy: ## Tidy go.sum and prune stale entries from go.mod
	$(GO) mod tidy

##@ Dashboard

.PHONY: ui-install
ui-install: ## Install the dashboard dependencies from the lockfile
	cd web && $(NPM) ci

.PHONY: ui-build
ui-build: ## Build the dashboard into internal/server/ui/dist
	cd web && $(NPM) run build

.PHONY: ui-lint
ui-lint: ## Lint and type-check the dashboard sources
	cd web && $(NPM) run lint
	cd web && $(NPM) run typecheck
	node scripts/tailwind-canonical.mjs web

.PHONY: ui-fmt
ui-fmt: ## Format the dashboard sources
	cd web && $(NPM) run fmt

.PHONY: ui-fmt-check
ui-fmt-check: ## Show dashboard formatting drift without rewriting any file
	cd web && $(NPM) run fmt:check

.PHONY: ui-build-check
ui-build-check: ui-build ## Verify the committed dashboard output matches a fresh build
	@entries=$$(git status --porcelain --untracked-files=all -- internal/server/ui/dist); \
	if [ -n "$$entries" ]; then \
		printf '$(RED)internal/server/ui/dist does not match a fresh build: run make ui-build, then commit internal/server/ui/dist with the sources it was built from$(RESET)\n'; \
		printf '%s\n' "$$entries"; \
		exit 1; \
	fi

.PHONY: ui-check
ui-check: ui-lint ui-fmt-check ui-build-check ## Run the dashboard gates: lint, format check, output drift

##@ Qualify module

TOOLS_LINT_GOOS := $(filter-out windows,$(LINT_GOOS))

.PHONY: test-tools
test-tools: ## Run the tool module's tests with the race detector
	@tmp=$$(mktemp "$${TMPDIR:-/tmp}/qualify_test.XXXXXX") && \
	trap 'rm -f "$$tmp"' EXIT; \
	(cd tools/qualify && $(GO) test -race -count=1 -json ./...) >"$$tmp"; status=$$?; \
	passed=$$(grep -cE '"Action":"pass".*"Test":"[^"]' "$$tmp"); \
	if [ "$$passed" -eq 0 ]; then \
		printf '$(RED)tools/qualify: zero executed tests reported$(RESET)\n'; \
		cat "$$tmp"; \
		exit 1; \
	fi; \
	if [ "$$status" -ne 0 ]; then \
		cat "$$tmp"; \
		exit $$status; \
	fi; \
	printf '$(GREEN)tools/qualify: %s tests executed$(RESET)\n' "$$passed"

.PHONY: test-all
test-all: test test-tools ## Run the root module's tests then the tool module's

.PHONY: lint-tools
lint-tools: ## Run golangci-lint for the tool module (LINT_GOOS minus windows)
	@failed=''; \
	for goos in $(TOOLS_LINT_GOOS); do \
		printf '$(BOLD)golangci-lint (tools/qualify): GOOS=%s$(RESET)\n' "$$goos"; \
		(cd tools/qualify && GOOS=$$goos $(LINTER) run ./...) || failed="$$failed $$goos"; \
	done; \
	if [ -n "$$failed" ]; then \
		printf '$(RED)findings reported for:$(RESET)$(BOLD)%s$(RESET)\n' "$$failed"; \
		exit 1; \
	fi

.PHONY: lint-tools-no-tests
lint-tools-no-tests: ## Fail if tool-module code is reachable only from its own test
	@failed=''; \
	for goos in $(TOOLS_LINT_GOOS); do \
		printf '$(BOLD)golangci-lint (tools/qualify, shipped code only): GOOS=%s$(RESET)\n' "$$goos"; \
		(cd tools/qualify && GOOS=$$goos $(LINTER) run --config ../../.golangci-no-tests.yml --tests=false ./...) || failed="$$failed $$goos"; \
	done; \
	if [ -n "$$failed" ]; then \
		printf '$(RED)findings reported for:$(RESET)$(BOLD)%s$(RESET)\n' "$$failed"; \
		exit 1; \
	fi

.PHONY: tidy-tools
tidy-tools: ## Tidy the tool module's go.sum
	cd tools/qualify && $(GO) mod tidy

.PHONY: qualify-live
qualify-live: ## Drive a live capture (spends provider quota; opt-in gated)
	cd tools/qualify && $(GO) test -count=1 -timeout 0 -v -run '^TestQualificationProfile$$' ./probe/...

.PHONY: qualify-report
qualify-report: ## Re-derive a report from a saved capture directory and render it (CAPTURE_DIR=path PROFILE=path)
	cd tools/qualify && SORTIE_CLIENTPROTOCOL_QUALIFICATION_CAPTURE_DIR=$(CAPTURE_DIR) SORTIE_CLIENTPROTOCOL_QUALIFICATION_PROFILE=$(PROFILE) $(GO) test -count=1 -v -run TestQualifyReport ./eval/...

.PHONY: qualify-reemit
qualify-reemit: ## Re-emit derived artifacts for a saved capture directory (CAPTURE_DIR=path PROFILE=path)
	@if [ -z "$(CAPTURE_DIR)" ]; then printf '$(RED)CAPTURE_DIR must be set to a path resolvable from tools/qualify/eval, e.g. CAPTURE_DIR=../probe/testdata/gemini-cli$(RESET)\n'; exit 1; fi
	@if [ -z "$(PROFILE)" ]; then printf '$(RED)PROFILE must be set to a path resolvable from tools/qualify/eval, e.g. PROFILE=../profiles/gemini-cli.json$(RESET)\n'; exit 1; fi
	cd tools/qualify && SORTIE_CLIENTPROTOCOL_QUALIFICATION_CAPTURE_DIR=$(CAPTURE_DIR) SORTIE_CLIENTPROTOCOL_QUALIFICATION_PROFILE=$(PROFILE) $(GO) test -count=1 -run TestQualifyReemit ./eval/...

##@ Utilities

.PHONY: version
version: ## Print the current version string
	@printf '$(BOLD)$(BIN)$(RESET) version $(CYAN)$(VERSION)$(RESET)\n'

.PHONY: help
help: ## Show this help message and exit
ifdef _COLORS_OK
	@printf '\n'
	@printf '$(CYAN)  ███████╗ ██████╗ ██████╗ ████████╗██╗███████╗$(RESET)\n'
	@printf '$(CYAN)  ██╔════╝██╔═══██╗██╔══██╗╚══██╔══╝██║██╔════╝$(RESET)\n'
	@printf '$(CYAN)  ███████╗██║   ██║██████╔╝   ██║   ██║█████╗  $(RESET)\n'
	@printf '$(CYAN)  ╚════██║██║   ██║██╔══██╗   ██║   ██║██╔══╝  $(RESET)\n'
	@printf '$(CYAN)  ███████║╚██████╔╝██║  ██║   ██║   ██║███████╗$(RESET)\n'
	@printf '$(CYAN)  ╚══════╝ ╚═════╝ ╚═╝  ╚═╝   ╚═╝   ╚═╝╚══════╝$(RESET)\n'
else
	@printf '\n  Sortie\n'
endif
	@printf '  $(DIM)Turns issue tickets into autonomous sessions$(RESET)\n\n'
	@printf '$(BOLD)Usage$(RESET)\n'
	@printf '  make $(CYAN)<target>$(RESET) [$(CYAN)VAR=value$(RESET) ...]\n'
	@awk -v bold='$(BOLD)' -v cmd='$(BOLD)$(YELLOW)' -v reset='$(RESET)' \
		'BEGIN { FS = ":.*##" } \
		/^##@/  { printf "\n%s%s%s\n", bold, substr($$0, 5), reset } \
		/^[a-zA-Z0-9_][a-zA-Z0-9_-]*:.*## / \
		        { printf "  %s%-24s%s %s\n", cmd, $$1, reset, $$2 }' \
		$(MAKEFILE_LIST)
	@printf '\n$(BOLD)Variables$(RESET)\n'
	@printf '  $(CYAN)%-24s$(RESET) %s\n' \
		'PKG'      ' Package filter for test targets (default: ./...)' \
		'RUN'      ' Test name filter, passed to -run' \
		'INSTALL'  ' Runtime install command for ssh-lab (default: none)' \
		'LINT_GOOS' ' GOOS values the lint targets iterate' \
		'VERSION'  ' Override version string (default: git describe)' \
		'NO_COLOR' ' Disable color output (https://no-color.org/)'
	@printf '\n'
