"""Run with uv run --no-project --with z3-solver==4.13.4.0 python features/genui/prove.py

One atomic step per event. Validation, authority and trusted confirmation are
inputs from the host. Count tracks one arbitrary durable business key. Commands
for other keys stutter in this projection. -1 denotes absent tags and cursor.
"""

from collections import namedtuple

from z3 import And, Bool, Bools, If, Implies, Ints, Not, Or, Solver, sat, unsat


State = namedtuple("State", "epoch rev view valid cache_epoch cache_rev cursor count")
initial = State(0, 0, -1, False, -1, -1, -1, 0)
s = State(*Ints("epoch rev view"), Bool("valid"), *Ints("cache_epoch cache_rev cursor count"))
epoch, rev, cursor = Ints("event_epoch event_rev event_cursor")
valid, authorized, risky, confirmed = Bools("candidate_valid authorized risky confirmed")


def invariant(x):
    fallback = And(x.rev == 0, x.view == -1, Not(x.valid))
    active = And(x.rev > 0, x.view == x.epoch, x.valid)
    empty = And(x.cache_epoch == -1, x.cache_rev == -1, x.cursor == -1)
    cached = And(active, x.cache_epoch == x.epoch, x.cache_rev == x.rev, x.cursor >= 0)
    return And(x.epoch >= 0, Or(fallback, active), Or(empty, cached),
               x.count >= 0, x.count <= 1)


def step(event, omit=None):
    guards = dict(epoch=epoch == s.epoch, revision=rev == s.rev)
    if event == "switch":
        return initial._replace(epoch=s.epoch + 1, count=s.count)
    if event in ("publish", "rollback"):
        guards.update(validation=valid)
        target = State(s.epoch, s.rev + 1, epoch, valid, -1, -1, -1, s.count)
    elif event == "data":
        guards.update(active=s.valid, cursor=cursor > s.cursor)
        target = s._replace(cache_epoch=epoch, cache_rev=rev, cursor=cursor)
    elif event == "command":
        guards.update(active=s.valid, auth=authorized, confirmation=Or(Not(risky), confirmed),
                      unseen=s.count == 0)
        target = s._replace(count=s.count + 1)
    else:
        raise ValueError(event)
    if omit is not None:
        del guards[omit]
    accept = And(*guards.values())
    return State(*(If(accept, new, old) for new, old in zip(target, s)))


def safe(event, t):
    changed = Or(*(a != b for a, b in zip(t, s)))
    current = And(epoch == s.epoch, rev == s.rev)
    if event == "switch":
        rule = And(t.epoch == s.epoch + 1, t.rev == 0, t.cursor == -1)
    elif event in ("publish", "rollback"):
        rule = Implies(changed, And(current, valid, t.rev == s.rev + 1, t.cursor == -1))
    elif event == "data":
        rule = Implies(changed, And(current, s.valid, t.cursor == cursor, t.cursor > s.cursor))
    else:
        rule = Implies(changed, And(current, s.view == s.epoch, s.valid, authorized,
                                    Implies(risky, confirmed), s.count == 0, t.count == 1))
    # Each transition may write only its own projection of the state.
    frozen = {
        "switch": ("count",),
        "publish": ("epoch", "count"),
        "rollback": ("epoch", "count"),
        "data": ("epoch", "rev", "view", "valid", "count"),
        "command": State._fields[:-1],
    }
    return And(invariant(t), rule, *(getattr(t, k) == getattr(s, k) for k in frozen[event]))


def check(name, expected, *conditions):
    solver = Solver()
    solver.add(*conditions)
    result = solver.check()
    if result != expected:
        detail = solver.model() if result == sat else solver.reason_unknown()
        raise AssertionError(f"{name} expected {expected}, got {result} {detail}")
    print(result, name)


if __name__ == "__main__":
    check("base violation", unsat, Not(invariant(initial)))
    check("first publish", sat, *(a == b for a, b in zip(s, initial)), step("publish").valid)
    for event in ("switch", "publish", "rollback", "data", "command"):
        t = step(event)
        check(f"{event} safety violation", unsat, invariant(s), Not(safe(event, t)))
        progress = dict(switch=t.epoch > s.epoch, publish=t.rev > s.rev,
                        rollback=t.rev > s.rev, data=t.cursor > s.cursor,
                        command=And(risky, t.count > s.count))
        check(f"{event} progress", sat, invariant(s), s.valid, s.cursor >= 0, progress[event])

    for event, guards in {
        "publish": ("validation", "revision"),
        "rollback": ("epoch",),
        "data": ("epoch", "revision", "cursor", "active"),
        "command": ("epoch", "revision", "active", "auth", "confirmation", "unseen"),
    }.items():
        for guard in guards:
            check(f"{event} counterexample without {guard}", sat, invariant(s),
                  epoch >= 0, rev >= 0, cursor >= 0,
                  Not(safe(event, step(event, omit=guard))))
