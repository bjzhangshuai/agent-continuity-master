#!/usr/bin/env python3
"""Conformance examples for a single branch of Agent Continuity knowledge draft 1.

Go verifies the wire signatures before exporting the synthetic HTTP response.
The projection below consumes verified, authorized, decrypted events only.
Never infer authority from the fixture text or an embedded public key.
"""
import copy
import json
import os
import subprocess
import tempfile
from datetime import datetime, timezone
from graphlib import TopologicalSorter
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker

ROOT = Path(__file__).resolve().parents[1]


def schema(path):
    spec = json.loads((ROOT / path).read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(spec)
    return Draft202012Validator(spec, format_checker=FormatChecker())


PACKAGE = schema("api/schemas/task-state-v1.schema.json")
KNOWLEDGE = schema("docs/protocol/knowledge-draft-1.schema.json")


def project(events, task_id, branch_id, approved, now):
    """Reference for a small complete branch. Reject ambiguity in the input."""
    by_id = {e["event_id"]: e for e in events}
    if len(by_id) != len(events):
        raise ValueError("duplicate event")
    graph = {}
    for eid, event in by_id.items():
        if (event["task_id"], event["branch_id"]) != (task_id, branch_id):
            raise ValueError("outside scope")
        parents = set(event["parent_event_ids"] or [])
        if parents - by_id.keys():
            raise ValueError("missing ancestor")
        graph[eid] = parents

    ancestors, items, replaced = {}, {}, set()
    for eid in TopologicalSorter(graph).static_order():
        ancestors[eid] = set(graph[eid])
        for parent in graph[eid]:
            ancestors[eid].update(ancestors[parent])
        event = by_id[eid]
        if event["event_type"] != "knowledge.recorded":
            continue
        item = event.get("payload")
        if not KNOWLEDGE.is_valid(item):
            raise ValueError("malformed or unsupported payload")
        if item["state"] != "proposed" and eid not in approved:
            raise ValueError("missing independent approval")
        for ref in item["evidence_event_ids"]:
            if ref not in ancestors[eid] or by_id[ref].get("payload") is None:
                raise ValueError("missing evidence")
        for ref in item["supersedes_event_ids"]:
            if ref not in ancestors[eid] or ref not in items or items[ref]["key"] != item["key"]:
                raise ValueError("invalid supersession")
            replaced.add(ref)
        items[eid] = item

    heads = {}
    for eid, item in items.items():
        if eid in replaced:
            continue
        heads.setdefault(item["key"], []).append(eid)
    result = {}
    for key, ids in heads.items():
        if len(ids) > 1:
            result[key] = ("conflict", sorted(ids))
            continue
        eid = ids[0]
        item = items[eid]
        state = item["state"]
        if "valid_until" in item and now >= datetime.fromisoformat(item["valid_until"].replace("Z", "+00:00")):
            state = "expired"
        result[key] = (state, [eid])
    return result


def exercise(package):
    PACKAGE.validate(package)
    original = package["events"]
    task = package["task"]["task_id"]
    approvals = {"ev_old", "ev_current"}  # synthetic policy inputs, outside the signed body
    now = datetime(2026, 12, 13, tzinfo=timezone.utc)

    def view(events, approved=approvals):
        return project(events, task, "main", approved, now)

    expected = {"report.format": ("confirmed", ["ev_current"]), "report.test": ("proposed", ["ev_next"])}
    assert view(original) == view(original[::-1]) == expected
    # Deliberately mutated objects below exercise semantic checks after the
    # cryptographic layer. They are never represented as valid signed events.
    def rejected(events, reason, approved=approvals):
        try:
            view(events, approved)
        except ValueError as err:
            assert str(err) == reason, err
        else:
            raise AssertionError("accepted " + reason)

    rejected(original, "missing independent approval", {"ev_old"})
    rejected(original[1:], "missing ancestor")
    rejected(original + original[:1], "duplicate event")
    for field, value, reason in [
        ("profile", "unknown", "malformed or unsupported payload"),
        ("state", "proposed", "malformed or unsupported payload"),
        ("evidence_event_ids", [], "malformed or unsupported payload"),
        ("evidence_event_ids", ["ev_next"], "missing evidence"),
        ("supersedes_event_ids", ["ev_request"], "invalid supersession"),
        ("key", "different.key", "invalid supersession"),
    ]:
        events = copy.deepcopy(original)
        events[4]["payload"][field] = value
        rejected(events, reason)
    for field in ["task_id", "branch_id"]:
        events = copy.deepcopy(original)
        events[0][field] = "other"
        rejected(events, "outside scope")
    events = copy.deepcopy(original)
    events[4]["payload"]["valid_until"] = "2026-12-13T00:00:00Z"
    assert view(events)["report.format"] == ("expired", ["ev_current"])
    events = copy.deepcopy(original)
    events[4]["payload"]["state"] = "withdrawn"
    assert view(events)["report.format"] == ("withdrawn", ["ev_current"])
    events = copy.deepcopy(original)
    other = copy.deepcopy(events[4])
    other["event_id"] = "ev_parallel"
    other["payload"]["text"] = "改用 TSV。"
    events.append(other)
    assert view(events, approvals | {"ev_parallel"})["report.format"] == ("conflict", ["ev_current", "ev_parallel"])
    print("PASS: confirmed JSONL replaces CSV, next action remains proposed")
    print("PASS: scope, evidence, approval, conflict, withdrawal, expiry, malformed data and order")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="continuity-knowledge-") as temp:
        dest = Path(temp) / "fixture.json"
        subprocess.run(
            ["go", "test", "-count=1", "./internal/httpapi", "-run", "^TestKnowledgeDraftRoundTrip$"],
            cwd=ROOT, env=dict(os.environ, CONTINUITY_KNOWLEDGE_FIXTURE=str(dest)), check=True,
        )
        exercise(json.loads(dest.read_text(encoding="utf-8"))["package"])
