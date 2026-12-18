"""Check numbered chapters, Fleet requirement IDs and local Markdown inline links."""
from collections import Counter
from pathlib import Path
import re
import subprocess
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]


def missing_links(path):
    fence = None
    for line_no, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        marker = line.strip()[:3]
        if marker in ("```", "~~~"):
            if fence is None:
                fence = marker
            elif marker == fence:
                fence = None
            continue
        if fence:
            continue
        for link in re.findall(r"\]\(([^)\s]+)", re.sub(r"`[^`]*`", "", line)):
            url = urlsplit(link.strip("<>"))
            if url.scheme or url.netloc or not url.path or url.path.startswith("/"):
                continue
            if not (path.parent / unquote(url.path)).exists():
                yield f"{path.relative_to(ROOT)}:{line_no}: missing {url.path}"


def main():
    errors = []
    chapters = sorted(p.name[:2] for p in (ROOT / "docs").glob("[0-9][0-9]-*.md"))
    if chapters != [f"{i:02}" for i in range(len(chapters))]:
        errors.append(f"Expected consecutive unique chapter numbers from 00: {chapters}")

    for source, prefix, last in [
        ("docs/11-prd.md", "AU", 8),
        ("docs/11-prd.md", "FL", 12),
        ("features/fleet/api-proposal.md", "API", 8),
    ]:
        text = (ROOT / source).read_text(encoding="utf-8")
        ids = Counter(re.findall(rf"^\| ({prefix}\d+) \|", text, re.M))
        for key in sorted(set(ids) | {f"{prefix}{n:02}" for n in range(1, last + 1)}):
            if ids[key] != 1:
                errors.append(f"{source}: expected one {key}, found {ids[key]}")

    paths = subprocess.check_output(
        ["git", "ls-files", "-z", "-co", "--exclude-standard", "--", "*.md"], cwd=ROOT
    )
    for name in paths.decode().split("\0"):
        if name and (ROOT / name).is_file():
            errors.extend(missing_links(ROOT / name))
    if errors:
        raise SystemExit("\n".join(errors))
    print("PASS: chapter numbers, Fleet IDs and relative Markdown links")


if __name__ == "__main__":
    main()
