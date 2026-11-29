"""Collect notices for the Go and Vue code distributed in the iOS app."""

from pathlib import Path
import subprocess
import sys


def write_notices(output, name, directory):
    prefixes = ("LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS", "COPYRIGHT")
    notices = sorted(
        path for path in directory.iterdir()
        if path.is_file() and path.name.upper().startswith(prefixes)
    )
    if not notices:
        raise SystemExit(f"No license files found for {name}")

    output.write(f"\n## {name}\n")
    for notice in notices:
        output.write(f"\n### {notice.name}\n\n")
        output.write(notice.read_text(encoding="utf-8").rstrip() + "\n")


def main(destination):
    # The calling Task sets the same iOS target and CGO environment as go build.
    module_format = '{{with .Module}}{{if not .Main}}{{printf "%s\t%s\t%s" .Path .Version .Dir}}{{end}}{{end}}'
    modules = subprocess.check_output([
        "go", "list", "-deps", "-overlay", "build/ios/xcode/overlay.json",
        "-tags", "production,ios", "-f", module_format, ".",
    ], encoding="utf-8")
    go_version, goroot = subprocess.check_output(
        ["go", "env", "GOVERSION", "GOROOT"], encoding="utf-8"
    ).splitlines()

    frontend_notices = Path("frontend/dist/frontend-licenses.md").read_text(encoding="utf-8")
    with destination.open("w", encoding="utf-8", newline="\n") as output:
        output.write("# Third-party licenses\n\n")
        output.write("`@wailsio/runtime` uses the Wails license listed with the Go module below.\n\n")
        output.write(frontend_notices.rstrip() + "\n")
        # Vite reports bundled JavaScript modules; these packages supply CSS.
        for name in ("tailwindcss", "tw-animate-css"):
            write_notices(output, name, Path("frontend/node_modules") / name)
        write_notices(output, f"Go standard library ({go_version})", Path(goroot))
        for module in sorted(set(modules.splitlines()) - {""}):
            name, version, directory = module.split("\t")
            write_notices(output, f"{name} {version}", Path(directory))


if __name__ == "__main__":
    main(Path(sys.argv[1]))
