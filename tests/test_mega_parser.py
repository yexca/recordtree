from __future__ import annotations

import json

import pytest

from recordtree.exceptions import ImportRowError
from recordtree.importer.parsers import parse_mega_json
from recordtree.models import LinkItem


def test_parse_mega_json_reads_links_in_order() -> None:
    payload = {
        "MEGALinks": [
            {
                "MEGALinks": "https://example.invalid/1",
                "Size": 123,
                "FileNames": "[Actor][2026-01-02][Title 1.5][2026-01-03].MP4",
            },
            {"MEGALinks": " https://example.invalid/2 ", "Size": "456", "FileNames": "[Actor][Title].par2\r\n"},
        ]
    }

    links = parse_mega_json(json.dumps(payload), row_number=7)

    assert links == [
        LinkItem(
            link_order=1,
            mega_url="https://example.invalid/1",
            file_type=".mp4",
            size_bytes=123,
            formatted_size=None,
            file_name="[Actor][2026-01-02][Title 1.5][2026-01-03].MP4",
        ),
        LinkItem(
            link_order=2,
            mega_url="https://example.invalid/2",
            file_type=".par2",
            size_bytes=456,
            formatted_size=None,
            file_name="[Actor][Title].par2",
        ),
    ]


def test_parse_mega_json_reads_an_empty_list_as_no_links() -> None:
    assert parse_mega_json('{"MEGALinks": []}', row_number=3) == []


@pytest.mark.parametrize("item", [{}, {"FileNames": None}, {"FileNames": " "}])
def test_parse_mega_json_allows_a_missing_file_name(item: dict[str, object]) -> None:
    payload = {"MEGALinks": [{"MEGALinks": "https://example.invalid/file", "Size": 1, **item}]}

    links = parse_mega_json(json.dumps(payload))

    assert links[0].file_type is None
    assert links[0].file_name is None


@pytest.mark.parametrize(
    ("raw", "error_type"),
    [
        ("", "mega_json_parse_error"),
        ("{not json", "mega_json_parse_error"),
        ("null", "mega_json_invalid_root"),
        ("[]", "mega_json_invalid_root"),
        ('"text"', "mega_json_invalid_root"),
        ("{}", "mega_links_invalid"),
        ('{"MEGALinks": null}', "mega_links_invalid"),
        ('{"MEGALinks": "https://example.invalid/file"}', "mega_links_invalid"),
        ('{"MEGALinks": ["https://example.invalid/file"]}', "mega_links_invalid"),
        ('{"property": [{"Link": "https://example.invalid/file", "Size": 1, "Type": "mp4"}]}', "mega_links_invalid"),
        ('{"MEGALinks": [{"Size": 1, "FileNames": "file.mp4"}]}', "mega_link_missing"),
        ('{"MEGALinks": [{"MEGALinks": "https://example.invalid/file"}]}', "mega_size_invalid"),
        ('{"MEGALinks": [{"MEGALinks": "https://example.invalid/file", "Size": "bad"}]}', "mega_size_invalid"),
        ('{"MEGALinks": [{"MEGALinks": "https://example.invalid/file", "Size": -1}]}', "mega_size_invalid"),
    ],
)
def test_parse_mega_json_reports_invalid_shapes(raw: str, error_type: str) -> None:
    with pytest.raises(ImportRowError) as error:
        parse_mega_json(raw, row_number=3)

    assert error.value.error_type == error_type
    assert error.value.row_number == 3
