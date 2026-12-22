from __future__ import annotations

from datetime import date, datetime

import pytest

from recordtree.exceptions import ValidationError
from recordtree.models import ImportRecord
from recordtree.normalizers import (
    build_source_key,
    clean_text,
    normalize_date,
    normalize_file_type,
    normalize_search_text,
)


def _record(*, title: str = "Title", source: str = "Source", delivery_date: str | None = "2026-01-02") -> ImportRecord:
    return ImportRecord(
        actor_raw=" Actor ",
        delivery_date=delivery_date,
        title=title,
        entry_date="2026-01-03",
        note=None,
        upload_title="Upload",
        duplicate_search_raw=None,
        source_name=source,
        size_raw=None,
        size_bytes=3,
        source_row_number=2,
        links=[],
    )


def test_text_and_date_normalization() -> None:
    assert clean_text(None) is None
    assert clean_text("   ") is None
    assert clean_text("  value  ") == "value"
    assert normalize_search_text("  MIXED  ") == "mixed"
    assert normalize_date(datetime(2026, 1, 2, 3, 4, 5)) == "2026-01-02"
    assert normalize_date(date(2026, 1, 2)) == "2026-01-02"
    assert normalize_date("2026-01-02") == "2026-01-02"
    assert normalize_date("2026/01/02") == "2026-01-02"
    assert normalize_date("2026年1月2日") == "2026-01-02"
    assert normalize_date("2026年12月31日") == "2026-12-31"
    assert normalize_date("") is None


@pytest.mark.parametrize("raw", ["not-a-date", "26-01-02", "2026-02-30", "2026-01-00", "2026年2月30日", "2026年1月"])
def test_invalid_date_raises_validation_error(raw: str) -> None:
    with pytest.raises(ValidationError):
        normalize_date(raw)


@pytest.mark.parametrize(
    ("file_name", "expected"),
    [
        ("[Actor][2026-01-02][Title][2026-01-03].mp4", ".mp4"),
        ("[Actor][2026-01-02][Title 1.5][2026-01-03][1].M4A", ".m4a"),
        ("[Actor][Title].exe\r\n", ".exe"),
        ("[Actor][Title without an extension]", None),
        ("[Actor][Title].", None),
        ("", None),
        (None, None),
    ],
)
def test_file_type_is_the_extension_of_the_file_name(file_name: object, expected: str | None) -> None:
    assert normalize_file_type(file_name) == expected


def test_source_key_is_stable_and_sensitive() -> None:
    assert build_source_key(_record()) == build_source_key(_record())
    assert build_source_key(_record(title="Changed")) != build_source_key(_record())
    assert build_source_key(_record(source="Changed")) != build_source_key(_record())
    assert build_source_key(_record(delivery_date="2026-02-02")) != build_source_key(_record())
