from __future__ import annotations

import json

from recordtree.exceptions import ImportRowError
from recordtree.models import LinkItem
from recordtree.normalizers import clean_text, normalize_file_type


def parse_mega_json(raw: object, row_number: int | None = None) -> list[LinkItem]:
    text = clean_text(raw)
    if text is None:
        raise ImportRowError(
            "mega_json_parse_error",
            "MEGA JSON is empty.",
            row_number=row_number,
            raw_value=raw,
        )
    try:
        root = json.loads(text)
    except json.JSONDecodeError as error:
        raise ImportRowError(
            "mega_json_parse_error",
            f"MEGA JSON could not be parsed: {error.msg}",
            row_number=row_number,
            raw_value=text,
        ) from error
    if not isinstance(root, dict):
        raise ImportRowError(
            "mega_json_invalid_root",
            "MEGA JSON root must be an object.",
            row_number=row_number,
            raw_value=text,
        )
    # The export uses the key MEGALinks for both the list and the URL inside each item.
    items = root.get("MEGALinks")
    if not isinstance(items, list):
        raise ImportRowError(
            "mega_links_invalid",
            "MEGALinks must be a list.",
            row_number=row_number,
            raw_value=text,
        )
    return [_parse_link_item(item, index + 1, row_number) for index, item in enumerate(items)]


def _parse_link_item(item: object, order: int, row_number: int | None) -> LinkItem:
    if not isinstance(item, dict):
        raise ImportRowError(
            "mega_links_invalid",
            "Each MEGALinks item must be an object.",
            row_number=row_number,
            raw_value=item,
        )
    link = clean_text(item.get("MEGALinks"))
    if link is None:
        raise ImportRowError(
            "mega_link_missing",
            "MEGA link is missing.",
            row_number=row_number,
            raw_value=item,
        )
    size = _required_int(item.get("Size"), "mega_size_invalid", row_number)
    if size < 0:
        raise ImportRowError(
            "mega_size_invalid",
            "MEGA size must be non-negative.",
            row_number=row_number,
            raw_value=size,
        )
    file_name = clean_text(item.get("FileNames"))
    return LinkItem(
        link_order=order,
        mega_url=link,
        file_name=file_name,
        file_type=normalize_file_type(file_name),
        size_bytes=size,
        formatted_size=None,
    )


def _required_int(value: object, error_type: str, row_number: int | None) -> int:
    try:
        if isinstance(value, bool):
            raise ValueError
        return int(value)
    except (TypeError, ValueError) as error:
        raise ImportRowError(
            error_type,
            "MEGA size must be an integer.",
            row_number=row_number,
            raw_value=value,
        ) from error
