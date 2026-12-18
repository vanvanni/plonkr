"""Apply a batch of Plonkr edits to an existing Linux config file."""

import fcntl
import json
import os
import re
import stat
import sys
import tempfile
from contextlib import ExitStack


class EditError(Exception):
    pass


SECTION = re.compile(r"^[ \t]*\[([^\[\]]+)\][ \t]*(?:[#;].*)?$")
SETTING = re.compile(
    r"^([ \t]*)(?:([#;])[ \t]*)?([A-Za-z0-9_][A-Za-z0-9_.-]*)"
    r"(?:([ \t]*=[ \t]*)(.*)|[ \t]*(?:[#;].*)?)$"
)
MAX_FILE = 4 << 20


def replace_lines(lines, replacements, newline):
    indexes = {}
    for edit in replacements:
        indexes[edit["from"]] = []
        indexes[edit["to"].split("\n", 1)[0]] = []
    for index, (text, _) in enumerate(lines):
        if text in indexes:
            indexes[text].append(index)
    changes = []
    for number, edit in enumerate(replacements, 1):
        desired = edit["to"].split("\n")
        installed = None
        for index in indexes[desired[0]]:
            if index + len(desired) <= len(lines) and all(
                lines[index + offset][0] == text for offset, text in enumerate(desired)
            ):
                if installed is not None:
                    raise EditError(f"replace entry {number} matches multiple desired blocks")
                installed = index

        before = indexes[edit["from"]]
        if installed is not None:
            if any(not installed <= index < installed + len(desired) for index in before):
                raise EditError(f"replace entry {number} matches both old and desired text")
            continue
        if len(before) != 1:
            raise EditError(f"replace entry {number} needs exactly one old or desired match")
        changes.append((before[0], desired))

    for index, desired in sorted(changes, reverse=True):
        ending = lines[index][1]
        block = [(text, ending or newline) for text in desired]
        block[-1] = (desired[-1], ending)
        lines[index:index + 1] = block


def set_values(lines, section, settings, newline):
    headers = [
        (index, match[1].strip())
        for index, (text, _) in enumerate(lines)
        if (match := SECTION.fullmatch(text))
    ]
    if section:
        sections = [index for index, (_, name) in enumerate(headers) if name == section]
        if len(sections) != 1:
            raise EditError("expected exactly one matching INI section")
        selected = sections[0]
        start = headers[selected][0] + 1
        end = headers[selected + 1][0] if selected + 1 < len(headers) else len(lines)
    else:
        start, end = 0, headers[0][0] if headers else len(lines)

    active = {key: [] for key in settings}
    commented = {key: [] for key in settings}
    for index in range(start, end):
        match = SETTING.fullmatch(lines[index][0])
        if match and match[3] in settings:
            candidates = commented if match[2] else active
            candidates[match[3]].append((index, match))

    additions = []
    for key, value in settings.items():
        candidates = active[key] or commented[key]
        if len(candidates) > 1:
            raise EditError("multiple matching lines for a managed INI key")
        if not candidates:
            additions.append((key + " = " + value, newline))
            continue
        index, match = candidates[0]
        indent, comment, _, separator, old_value = match.groups()
        if comment or old_value is None or old_value.strip() != value.strip():
            lines[index] = (indent + key + (separator or " = ") + value, lines[index][1])

    if additions:
        while end > start and not lines[end - 1][0].strip():
            end -= 1
        if end and not lines[end - 1][1]:
            lines[end - 1] = (lines[end - 1][0], newline)
            additions[-1] = (additions[-1][0], "")
        lines[end:end] = additions


def apply_edits(data, edit):
    text = data.decode("utf-8")
    if "\0" in text or "\r" in text.replace("\r\n", ""):
        raise EditError("config must be UTF-8 text with LF or CRLF line endings")
    lines = []
    parts = text.split("\n")
    for part in parts[:-1]:
        lines.append((part[:-1], "\r\n") if part.endswith("\r") else (part, "\n"))
    if parts[-1]:
        lines.append((parts[-1], ""))
    newline = lines[0][1] if lines and lines[0][1] else "\n"
    replace_lines(lines, edit["replace"] or [], newline)
    if edit["set"]:
        set_values(lines, edit["section"], edit["set"], newline)
    return "".join(text + ending for text, ending in lines).encode("utf-8")


def file_version(info):
    return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def check_version(directory, name, info):
    current = os.stat(name, dir_fd=directory, follow_symlinks=False)
    if file_version(current) != file_version(info):
        raise EditError("target config changed during edit")


def write_config(directory, name, source, info, data):
    # Keep the temporary file in the pinned target directory for an atomic rename.
    fd, temp_path = tempfile.mkstemp(prefix=".plonkr-config-", dir=f"/proc/self/fd/{directory}")
    temp = os.path.basename(temp_path)
    try:
        with os.fdopen(fd, "wb") as target:
            target.write(data)
            target.flush()
            os.fchown(fd, info.st_uid, info.st_gid)
            os.fchmod(fd, stat.S_IMODE(info.st_mode))
            attributes = set(os.listxattr(source))
            for attr in set(os.listxattr(fd)) - attributes:
                os.removexattr(fd, attr)
            for attr in attributes:
                os.setxattr(fd, attr, os.getxattr(source, attr))
            os.fsync(fd)
        check_version(directory, name, info)
        os.replace(temp, name, src_dir_fd=directory, dst_dir_fd=directory)
    except Exception:
        try:
            os.unlink(temp, dir_fd=directory)
        except FileNotFoundError:
            pass
        raise


def edit_config(edit):
    parts = edit["path"].split("/")[1:]
    name = parts[-1]
    with ExitStack() as stack:
        flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
        directory = os.open("/", flags)
        stack.callback(os.close, directory)
        for part in parts[:-1]:
            directory = os.open(part, flags, dir_fd=directory)
            stack.callback(os.close, directory)
        # Serialize Plonkr writers across the inode changes caused by rename.
        fcntl.flock(directory, fcntl.LOCK_EX)
        source = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
        with os.fdopen(source, "rb") as file:
            info = os.fstat(source)
            if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
                raise EditError("target must be a regular file with one hard link")
            original = file.read(MAX_FILE + 1)
            if len(original) > MAX_FILE:
                raise EditError("target config exceeds 4 MiB")
            edited = apply_edits(original, edit)
            if len(edited) > MAX_FILE:
                raise EditError("edited config exceeds 4 MiB")
            if edited == original:
                check_version(directory, name, info)
                print("Config already up to date")
                return
            if apply_edits(edited, edit) != edited:
                raise EditError("config edits conflict")
            write_config(directory, name, source, info, edited)
            print("Updated config")


if __name__ == "__main__":
    try:
        payload = sys.stdin.buffer.read((1 << 20) + 1)
        if len(payload) > 1 << 20:
            raise EditError("config edit payload exceeds 1 MiB")
        edit_config(json.loads(payload))
    except EditError as error:
        sys.exit(f"config_edit: {error}")
    except OSError as error:
        sys.exit(f"config_edit: {error.strerror}")
    except ValueError:
        sys.exit("config_edit: invalid input or non-UTF-8 target config")
