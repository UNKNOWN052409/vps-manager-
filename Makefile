PYTHON ?= python3
CHECK = $(PYTHON) scripts/check.py

.PHONY: all build test test-fresh race vet lint policy clean nexus client sentry protocol chaos scale handoff

all: policy build test vet
build test vet:
	$(CHECK) $@

test-fresh:
	$(CHECK) test --fresh

race:
	$(CHECK) test --fresh --race

lint: policy vet

policy:
	$(CHECK) policy
	$(PYTHON) -m unittest discover -s scripts/tests -v

nexus client sentry protocol:
	$(CHECK) build --module $@

chaos:
	$(CHECK) build --module chaos/harness

scale:
	$(CHECK) build --module scale_test

test-%:
	$(CHECK) test --module $(if $(filter chaos,$*),chaos/harness,$(if $(filter scale,$*),scale_test,$*))

vet-%:
	$(CHECK) vet --module $(if $(filter chaos,$*),chaos/harness,$(if $(filter scale,$*),scale_test,$*))

clean:
	$(PYTHON) -c "from pathlib import Path; [p.unlink(missing_ok=True) for p in map(Path, ('execution', 'workload', 'sentry/agent'))]"

handoff:
	$(PYTHON) scripts/reality/verify_handoff.py --index audit/reality/HANDOFF-index.json --root .
