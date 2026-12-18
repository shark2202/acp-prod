"""uv run --no-project --with z3-solver==4.13.4.0 python features/genui/prove_terminal.py

One atomic server step, one approval and one arbitrary bridge ticket identity.
Epoch uniquely names a scope incarnation. Host inputs are trusted checks for
this request, including the actor/scope match and confirmation of the exact
decision. Keys identify intents, never separate copies of the approval.
"""

from collections import namedtuple

from z3 import And, Bools, If, Implies, Ints, Not, Or, Solver, sat, unsat


State = namedtuple("State", "epoch call now version result decisions winner issued_for app expires uses")
s = State(*Ints(" ".join(State._fields)))
base, web_key, tui_key = Ints("base web_key tui_key")
epoch, call, expected, deadline = Ints("request_epoch request_call expected deadline")
scope_ok, authorized, confirmed, approve, intent, authenticated = Bools(
    "scope_ok authorized confirmed approve explicit_open authenticated")
initial = State(0, 0, 0, base, 0, 0, -1, -1, -1, 0, 0)
keys = {"web": web_key, "tui": tui_key}
readonly = ("render", "resize", "reconnect")
inputs = And(base >= 0, expected >= 0, epoch >= 0, call >= 0, web_key >= 0, tui_key >= 0)


def invariant(x):
    pending = And(x.decisions == 0, x.result == 0, x.winner == -1)
    terminal = And(x.decisions == 1, Or(x.result == 1, x.result == -1), x.winner >= 0)
    empty = And(x.issued_for == -1, x.app == -1, x.expires == 0, x.uses == 0)
    issued = And(x.issued_for >= 0, x.issued_for <= x.epoch, x.expires > 0,
                 Implies(x.issued_for == x.epoch, x.app == x.call),
                 Or(x.uses == 0, x.uses == 1))
    return And(x.epoch >= 0, x.now >= 0, Or(pending, terminal),
               x.version == base + x.decisions, Or(empty, issued))


def step(event, omit=None):
    if event in readonly:
        return s
    if event == "tick":
        return s._replace(now=s.now + 1)
    if event == "switch":
        return s._replace(epoch=s.epoch + 1, call=call)

    guards = dict(scope=scope_ok, epoch=epoch == s.epoch, auth=authorized)
    if event in keys:
        guards.update(pending=s.result == 0, cas=expected == s.version, confirm=confirmed)
        target = s._replace(version=s.version + 1, decisions=s.decisions + 1,
                            result=If(approve, 1, -1), winner=keys[event])
    elif event == "issue":
        guards.update(call=call == s.call, intent=intent, fresh=s.issued_for == -1,
                      expiry=deadline > s.now)
        target = s._replace(issued_for=epoch, app=call, expires=deadline)
    elif event == "redeem":
        guards.update(call=call == s.app, current=s.issued_for == s.epoch,
                      login=authenticated, expiry=s.now < s.expires, unused=s.uses == 0)
        target = s._replace(uses=s.uses + 1)
    else:
        raise ValueError(event)
    if omit:
        del guards[omit]
    accept = And(*guards.values())
    return State(*(If(accept, new, old) for new, old in zip(target, s)))


def safe(event, t):
    # Compare whole records to rule out side effects, including implicit decisions.
    def same(x):
        return And(*(a == b for a, b in zip(t, x)))

    current = And(scope_ok, authorized, epoch == s.epoch)
    if event in readonly:
        rule = same(s)
    elif event == "tick":
        rule = same(s._replace(now=s.now + 1))
    elif event == "switch":
        rule = And(same(s._replace(epoch=s.epoch + 1, call=call)), t.issued_for < t.epoch)
    elif event in keys:
        rule = Or(same(s), And(current, confirmed, s.decisions == 0, expected == s.version,
                               same(s._replace(version=expected + 1, decisions=1,
                                               result=If(approve, 1, -1), winner=keys[event]))))
    elif event == "issue":
        rule = Or(same(s), And(current, intent, call == s.call, deadline > s.now,
                               s.issued_for == -1,
                               same(s._replace(issued_for=s.epoch, app=s.call, expires=deadline))))
    elif event == "redeem":
        rule = Or(same(s), And(current, authenticated, s.issued_for == epoch,
                               call == s.call, s.now < s.expires, s.uses == 0,
                               same(s._replace(uses=1))))
    else:
        raise ValueError(event)
    return And(invariant(t), rule)


def check(name, expected_result, *conditions):
    solver = Solver()
    solver.add(inputs, *conditions)
    result = solver.check()
    if result != expected_result:
        detail = solver.model() if result == sat else solver.reason_unknown()
        raise AssertionError(f"{name} expected {expected_result}, got {result} {detail}")
    print(result, name)


def check_projection():
    # One arbitrary canonical intent ID. -1 is not an action.
    action, other = Ints("action other")
    supported, online, interactive, allowed = Bools("supported online interactive allowed")
    native = And(supported, online, interactive, allowed)
    projected = If(native, action, -1)

    def violation(output):
        return And(output != -1, Or(Not(native), output != action))

    check("projection violation", unsat, action >= 0, violation(projected))
    check("projection retained", sat, action >= 0, projected == action)
    check("projection fallback", sat, action >= 0, Not(interactive), projected == -1)
    check("projection wrong action", sat, action >= 0, other >= 0,
          violation(If(native, other, -1)))
    check("projection missing capability guard", sat, action >= 0,
          Not(supported), violation(If(And(online, interactive, allowed), action, -1)))


if __name__ == "__main__":
    check_projection()
    check("terminal base violation", unsat, Not(invariant(initial)))
    common = ("scope", "epoch", "auth")
    mutations = {
        "web": common + ("pending", "cas", "confirm"),
        "tui": common + ("pending", "cas", "confirm"),
        "issue": common + ("call", "intent", "fresh", "expiry"),
        "redeem": common + ("call", "current", "login", "expiry", "unused"),
    }
    for event in (*readonly, "tick", "switch", *mutations):
        t = step(event)
        check(f"{event} safety violation", unsat, invariant(s), Not(safe(event, t)))
        if event in mutations:
            check(f"{event} progress", sat, invariant(s), web_key != tui_key,
                  Or(*(a != b for a, b in zip(t, s))))
            for guard in mutations[event]:
                check(f"{event} counterexample without {guard}", sat, invariant(s),
                      web_key != tui_key, Not(safe(event, step(event, omit=guard))))
