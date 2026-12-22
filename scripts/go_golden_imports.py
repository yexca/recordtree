"""Workbooks for the golden files of the Go workbook reader and importer.

A workbook is a dict of the XML parts that differ from ``PARTS``. Python and Go both zip the same
parts, so the golden files hold text instead of binary workbooks. ``go_golden.py`` runs this module.
"""

from __future__ import annotations

from collections.abc import Callable, Iterable, Iterator
from dataclasses import asdict
from datetime import date, datetime
from io import BytesIO
import json
from pathlib import Path
import random
import sqlite3
from typing import Any, BinaryIO
import warnings
from xml.sax.saxutils import escape, quoteattr
import zipfile

from openpyxl import load_workbook
from openpyxl.utils import get_column_letter

from recordtree import app as app_module
from recordtree import db
from recordtree.exceptions import ImportRowError, RecordTreeError
from recordtree.importer import parsers

MAIN = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
OFFICE = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
PACKAGE = "http://schemas.openxmlformats.org/package/2006"
SPREADSHEET_TYPE = "application/vnd.openxmlformats-officedocument.spreadsheetml"
SHEET = "xl/worksheets/sheet1.xml"

# The workbooks have no default cell style, and some are damaged on purpose.
warnings.filterwarnings("ignore", module="openpyxl")

Row = dict[str, object]
Parts = dict[str, str]


def _relationships(*targets: tuple[str, str]) -> str:
    items = "".join(f'<Relationship Id="rId{i}" Type="{OFFICE}/{kind}" Target="{target}"/>' for i, (kind, target) in enumerate(targets, 1))
    return f'<Relationships xmlns="{PACKAGE}/relationships">{items}</Relationships>'


def _workbook(*sheet_ids: str, properties: str = "", active: int | None = None) -> str:
    sheets = "".join(f'<sheet name="S{i}" sheetId="{i}"{id_}/>' for i, id_ in enumerate((f' r:id="{s}"' if s else "" for s in sheet_ids), 1))
    views = "" if active is None else f'<bookViews><workbookView activeTab="{active}"/></bookViews>'
    return f'<workbook xmlns="{MAIN}" xmlns:r="{OFFICE}"><workbookPr{properties}/>{views}<sheets>{sheets}</sheets></workbook>'


PARTS: Parts = {
    "[Content_Types].xml": (
        f'<Types xmlns="{PACKAGE}/content-types">'
        '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
        '<Default Extension="xml" ContentType="application/xml"/>'
        f'<Override PartName="/xl/workbook.xml" ContentType="{SPREADSHEET_TYPE}.sheet.main+xml"/>'
        f'<Override PartName="/xl/sharedStrings.xml" ContentType="{SPREADSHEET_TYPE}.sharedStrings+xml"/>'
        "</Types>"
    ),
    "_rels/.rels": _relationships(("officeDocument", "xl/workbook.xml")),
    "xl/workbook.xml": _workbook("rId1"),
    "xl/_rels/workbook.xml.rels": _relationships(
        ("worksheet", "worksheets/sheet1.xml"),
        ("worksheet", "/xl/worksheets/sheet2.xml"),
        ("chartsheet", "chartsheets/sheet1.xml"),
        ("styles", "styles.xml"),
        ("sharedStrings", "sharedStrings.xml"),
    ),
    "xl/sharedStrings.xml": f'<sst xmlns="{MAIN}"/>',
    "xl/styles.xml": f'<styleSheet xmlns="{MAIN}"><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs></styleSheet>',
}


def write_workbook(file: Path | BinaryIO, parts: Parts) -> None:
    with zipfile.ZipFile(file, "w", zipfile.ZIP_DEFLATED) as archive:
        for name, text in (PARTS | parts).items():
            archive.writestr(name, text)


def _sheet(cells: str, dimension: str | None = None) -> str:
    size = f'<dimension ref="{dimension}"/>' if dimension else ""
    return f'<worksheet xmlns="{MAIN}">{size}<sheetData>{cells}</sheetData></worksheet>'


# --- Reader -------------------------------------------------------------------------------------


def _cells(*cells: str) -> str:
    """One row per cell, so a difference names the cell."""
    return _sheet("".join(f'<row r="{i}">{cell}</row>' for i, cell in enumerate(cells, 1)))


def _dates(formats: Iterable[str | int], values: Iterable[str], properties: str = "") -> Parts:
    """One column per format and one row per value."""
    codes = list(formats)
    custom = "".join(f"<numFmt numFmtId={quoteattr(str(200 + i))} formatCode={quoteattr(code)}/>" for i, code in enumerate(codes) if isinstance(code, str))
    styles = "".join(f'<xf numFmtId="{200 + i if isinstance(code, str) else code}"/>' for i, code in enumerate(codes))
    rows = "".join("<row>" + "".join(f'<c s="{i}"><v>{value}</v></c>' for i in range(len(codes))) + "</row>" for value in values)
    return {
        "xl/workbook.xml": _workbook("rId1", properties=properties),
        "xl/styles.xml": f'<styleSheet xmlns="{MAIN}"><numFmts>{custom}</numFmts><cellXfs>{styles}</cellXfs></styleSheet>',
        SHEET: _sheet(rows),
    }


SERIALS = ["0", "0.25", "0.0000001", "0.9999999999", "1", "1.5", "59", "59.5", "60", "61", "46024", "46024.123456789", "46024.99999999999", "-1", "-1.25", "2958465", "2958466", "1E20", "12345678901234567890"]
TWO_SHEETS = {SHEET: _sheet("<row><c><v>1</v></c></row>"), "xl/worksheets/sheet2.xml": _sheet("<row><c><v>2</v></c></row>")}
NUMBER_ROW = '<row r="{0}"><c r="A{0}"><v>{0}</v></c></row>'

READER_WORKBOOKS: dict[str, Parts] = {
    "inline strings": {
        SHEET: _cells(
            '<c t="inlineStr"><is><t>plain</t></is></c>',
            '<c t="inlineStr"><is><t xml:space="preserve">  spaces  </t></is></c>',
            '<c t="inlineStr"><is><r><rPr><b/></rPr><t>rich </t></r><r><t>text</t></r></is></c>',
            '<c t="inlineStr"><is><t>漢字</t><rPh sb="0" eb="2"><t>かんじ</t></rPh><phoneticPr fontId="1"/></is></c>',
            '<c t="inlineStr"><is><t>a_x000D_b _x005F_x000D_ x005F_</t></is></c>',
            '<c t="inlineStr"><is><t>&lt;&amp;&#x3042;&#13;&#10;&quot;&gt;</t></is></c>',
            '<c t="inlineStr"><is><t>line\r\nbreak\rreturn\ttab</t></is></c>',
            '<c t="inlineStr"><is><t><![CDATA[<raw>&amp;]]> and <!-- comment -->more</t></is></c>',
            '<c t="inlineStr"><is><t></t></is></c>',
            '<c t="inlineStr"><is/></c>',
            '<c t="inlineStr"/>',
            '<c t="inlineStr"><v>ignored</v></c>',
        )
    },
    "shared strings": {
        "xl/sharedStrings.xml": (
            f'<sst xmlns="{MAIN}" count="6" uniqueCount="6"><si><t>first</t></si><si><r><t>rich </t></r><r><rPr><i/></rPr><t xml:space="preserve">text </t></r></si>'
            "<si><t>漢字</t><rPh sb=\"0\" eb=\"2\"><t>かんじ</t></rPh></si><si><t>a_x000D_b _x005F_x000D_ x005F_</t></si><si><t/></si><si/></sst>"
        ),
        SHEET: _cells(*(f'<c t="s"><v>{index}</v></c>' for index in (3, 0, 1, 2, 0, 4, 5)), '<c t="s"/>'),
    },
    "formulas and errors": {
        SHEET: _cells(
            '<c t="str"><f>A1</f><v>text</v></c>',
            '<c t="str"><f>A1</f><v></v></c>',
            '<c t="str"><f>A1</f></c>',
            "<c><f>1+1</f><v>2</v></c>",
            "<c><f>1+1</f></c>",
            '<c t="b"><f>TRUE()</f><v>1</v></c>',
            '<c t="b"><v>0</v></c>',
            '<c t="e"><f>1/0</f><v>#DIV/0!</v></c>',
            '<c t="e"><v>#N/A</v></c>',
        )
    },
    "numbers": {
        SHEET: _cells(
            *(f"<c><v>{number}</v></c>" for number in ("0", "7", "-3", "007", "7.0", "1.5", "-0.0", "1e3", "1.5E-7", "1E+22", "0.1", "9223372036854775807", "9223372036854775808", "-12345678901234567890", " 8 ")),
            '<c t="n"><v>9</v></c>',
            "<c/>",
            "<c><v/></c>",
        )
    },
    "dates": _dates(
        ["General", 14, 22, 20, 46, "yyyy\\-mm\\-dd", "[h]:mm:ss.000"],
        SERIALS,
    ),
    "dates since 1904": _dates([0, 14, 46], SERIALS, ' date1904="1"'),
    "number formats": _dates(
        [
            *range(0, 60),
            'yyyy"年"m"月"d"日"', "[$-411]yyyy/m/d", "[Red]0", "[Red]d", "0.00;d", "d;0", "\\d0", "_d0", "_dd", '"d"0', '0"d', "[ss]", "[H]:mm", "[H]",
            "[mm]", "[hhh]0", "[$d]0", '[$"]d', "General", "@", "mm:ss", "S", "#,##0", "D/M/YY", '0.00E+00" h"',
        ],
        ["46024.5"],
    ),
    "ISO dates": {
        SHEET: _cells(
            *(
                f'<c t="d"><v>{text}</v></c>'
                for text in ("2026-01-02T03:04:05", "2026-01-02T03:04:05.678Z", "2026-01-02T03:04", "2026-01-02", "2026-01-02 03:04:05", "03:04:05", "T03:04", "03:04:05.5")
            )
        )
    },
    "gaps and missing references": {
        SHEET: _sheet(
            '<row r="2"><c r="C2"><v>1</v></c><c><v>2</v></c><c r="B2"><v>3</v></c><c><v>4</v></c></row><row><c><v>5</v></c></row>'
            '<row r="7" spans="1:3"/><row r="9"><extLst/><c r="AA9"><v>6</v></c></row>',
            "B2:AB12",
        )
    },
    "rows out of order": {SHEET: _sheet("".join(NUMBER_ROW.format(number) for number in (1, 3, 2, 3, 5, 5)))},
    "smaller dimension": {SHEET: _sheet("".join(f'<row r="{i}"><c r="A{i}"><v>1</v></c><c r="B{i}"><v>2</v></c><c r="C{i}"><v>3</v></c></row>' for i in range(1, 5)), "$A$1:$B$3")},
    "single cell dimension": {SHEET: _sheet("", "A1")},
    "column dimension": {SHEET: _sheet(NUMBER_ROW.format(1), "A:C")},
    "row dimension": {SHEET: _sheet(NUMBER_ROW.format(1) + NUMBER_ROW.format(2), "1:1")},
    "no dimension": {SHEET: _sheet(NUMBER_ROW.format(4))},
    "no sheet data": {SHEET: f'<worksheet xmlns="{MAIN}"/>'},
    "namespace prefix": {
        SHEET: f'<x:worksheet xmlns:x="{MAIN}"><x:dimension ref="A1"/><x:sheetData><x:row r="1"><x:c r="A1"><x:v>1</x:v></x:c></x:row></x:sheetData></x:worksheet>'
    },
    "content around the cells": {
        SHEET: (
            f'\ufeff<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<worksheet xmlns="{MAIN}">\n <sheetPr><tabColor rgb="FF0000"/></sheetPr>\n'
            f' <dimension ref="A1:A1"/>\n <cols><col min="1" max="1" width="9"/></cols>\n <sheetData>\n  {NUMBER_ROW.format(1)}\n </sheetData>\n'
            ' <mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells>\n</worksheet>\n'
        )
    },
    "first sheet by default": {**TWO_SHEETS, "xl/workbook.xml": _workbook("rId1", "rId2")},
    "active second sheet": {**TWO_SHEETS, "xl/workbook.xml": _workbook("rId1", "rId2", active=1)},
    "sheets in another order": {**TWO_SHEETS, "xl/workbook.xml": _workbook("rId2", "rId1", active=0)},
    "sheet without an id": {**TWO_SHEETS, "xl/workbook.xml": _workbook("", "rId2", active=0)},
    "active sheet out of range": {**TWO_SHEETS, "xl/workbook.xml": _workbook("rId1", active=1)},
    "active chart sheet": {
        "xl/workbook.xml": _workbook("rId3"),
        "xl/chartsheets/sheet1.xml": f'<chartsheet xmlns="{MAIN}"><sheetViews><sheetView workbookViewId="0"/></sheetViews></chartsheet>',
    },
    "missing sheet": {},
    "unclosed sheet": {SHEET: _sheet(NUMBER_ROW.format(1)).removesuffix("</worksheet>")},
    "cut in a row": {SHEET: _sheet(NUMBER_ROW.format(1) + NUMBER_ROW.format(2)).partition("<v>2")[0]},
    "damage after the cells": {SHEET: _sheet(NUMBER_ROW.format(1)).replace("</sheetData>", "</sheetData><x></y>")},
    "control character": {SHEET: _cells('<c t="inlineStr"><is><t>\x0b</t></is></c>')},
    "unknown shared string": {SHEET: _cells('<c t="s"><v>0</v></c>')},
    "invalid shared string": {SHEET: _cells('<c t="s"><v>x</v></c>')},
    "invalid number": {SHEET: _cells("<c><v>x</v></c>")},
    "invalid decimal number": {SHEET: _cells("<c><v>1.x</v></c>")},
    "invalid boolean": {SHEET: _cells('<c t="b"><v>true</v></c>')},
    "invalid ISO date": {SHEET: _cells('<c t="d"><v>2026-02-30</v></c>')},
    "invalid cell reference": {SHEET: _cells('<c r="AAAA1"><v>1</v></c>')},
    "cell reference without a row": {SHEET: _cells('<c r="A"><v>1</v></c>')},
    "invalid row number": {SHEET: _sheet('<row r="x"/>')},
    "invalid dimension": {SHEET: _sheet("", "A1:B2:C3")},
}


def _typed_cell(value: object) -> dict[str, str] | None:
    """The type and text of a cell value. The Go reader returns times of day and durations as text."""
    match value:
        case None | "":
            return None
        case bool():
            return {"bool": str(value).lower()}
        case int():
            return {"int": str(value)} if -(1 << 63) <= value < 1 << 63 else {"str": str(value)}
        case float():
            return {"float": repr(value)}
        case datetime() | date():
            return {"datetime": datetime.fromisoformat(value.isoformat()).isoformat()}
        case _:
            return {"str": str(value)}


def _read(file: BinaryIO) -> dict[str, object]:
    """Reads the active sheet as ``ExcelImporter`` does. Empty rows and trailing empty cells are left out."""
    try:
        workbook = load_workbook(file, read_only=True, data_only=True)
        last_row = workbook.active.max_row or 0
        workbook.active.reset_dimensions()
        rows = []
        # Without a width, openpyxl cuts a row after the cell that comes last in the file.
        for number, values in enumerate(workbook.active.iter_rows(max_col=200, values_only=True), start=1):
            cells = [_typed_cell(value) for value in values]
            while cells and cells[-1] is None:
                cells.pop()
            if cells:
                rows.append([number, *cells])
        return {"last_row": last_row, "rows": rows}
    except Exception:  # openpyxl has no common error type for damaged files.
        return {"fails": True}


def workbook_sections() -> dict[str, object]:
    cases = []
    for name, parts in READER_WORKBOOKS.items():
        file = BytesIO()
        write_workbook(file, parts)
        cases.append({"name": name, "parts": parts, **_read(file)})
    return {"parts": PARTS, "cases": cases}


# --- MEGA JSON ----------------------------------------------------------------------------------


def _item(**values: str) -> str:
    """A list with one link item. The values are JSON texts."""
    item = {"MEGALinks": '"https://example.invalid/file"', "Size": "1", "FileNames": '"a.mp4"'} | values
    return '{"MEGALinks": [{' + ", ".join(f'"{name}": {text}' for name, text in item.items() if text) + "}]}"


MEGA_JSON = [
    '{"MEGALinks": []}', ' {"MEGALinks" : [ ] }\r\n',
    '{"MEGALinks": [{"MEGALinks": "https://example.invalid/1", "Size": 123, "FileNames": "[Actor][2026-01-02][Title 1.5].MP4"},'
    ' {"MEGALinks": " https://example.invalid/2 ", "Size": "456", "FileNames": "[Actor][Title].par2\\r\\n", "Other": {"a": [1]}}]}',
    _item(FileNames=""), _item(FileNames="null"), _item(FileNames='" "'), _item(FileNames='"no extension"'), _item(FileNames='"dot."'), _item(FileNames="5"),
    _item(FileNames="NaN"), _item(FileNames='"NaN \\"NaN\\" Infinity"', Size="NaN"), _item(FileNames='"\\u58f0\\ud83c\\udfb5\\/.M4A"'), _item(FileNames='"声\U0001f3b5 \x7f.zip"'),
    *(
        _item(Size=size)
        for size in (
            "0", "-0", "-1", "-0.5", "-1.5", "1.9", "1e3", "1E-3", "9223372036854775807", "true", "null", "", "[]", "{}",
            '"7"', '" 7 "', '"+7"', '"-7"', '"-0"', '"007"', '"1_000"', '"1__0"', '"_1"', '"1_"', '"+_1"', '"+"', '""', '"1.0"', '"1e3"', '"0x10"', '"7 7"', '"- 7"',
            '"\\u3000７\\u3000"', '"１２３"', '"٣"', '"𝟗𝟎"', '"²"', '"bad"',
        )
    ),
    _item(MEGALinks=""), _item(MEGALinks="null"), _item(MEGALinks='" "'), _item(MEGALinks="7"), _item(MEGALinks='""', Size='"bad"'),
    # The last of several equal names wins, and letter case counts.
    '{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "MEGALinks": "https://example.invalid/b", "Size": 1, "Size": 2}]}',
    '{"MEGALinks": 1, "MEGALinks": []}', '{"MEGALinks": [], "MEGALinks": null}', '{"megalinks": []}', '{"MEGALinks": [], "megalinks": 1}',
    '{"MEGALinks": [{"MEGALinks": "https://example.invalid/a", "MEGAlinks": "https://example.invalid/b", "Size": 1, "size": 2}]}',
    "{not json", "{'MEGALinks': []}", '{"MEGALinks": [],}', '{"MEGALinks": [1,]}', '{"MEGALinks": []} x', '{"MEGALinks": [}', '{"MEGALinks": []', '{"MEGALinks": [], "a": 01}',
    '{"MEGALinks": [], "a": "\t"}', '{"MEGALinks": [], "a": "\\x"}', '{"MEGALinks": [], "a": -NaN}', '{"MEGALinks": [], "a": -Infinity}', '{"MEGALinks": [], "a": nan}', "\ufeff{}",
    "null", "[]", '"text"', "7", "true", "NaN", "{}", '{"MEGALinks": null}', '{"MEGALinks": "https://example.invalid/file"}', '{"MEGALinks": {}}',
    '{"MEGALinks": ["https://example.invalid/file"]}', '{"MEGALinks": [null]}', '{"MEGALinks": [7]}',
    '{"MEGALinks": [{"MEGALinks": "https://example.invalid/file", "Size": 1}, {}]}', '{"property": [{"Link": "https://example.invalid/file", "Size": 1, "Type": "mp4"}]}',
]


def _mega_json(text: str) -> dict[str, object]:
    try:
        return {"in": text, "links": [asdict(link) for link in parsers.parse_mega_json(text)]}
    except ImportRowError as error:
        return {"in": text, "error": {"type": error.error_type, "message": error.message, "raw_value": error.raw_value}}


# --- Imports ------------------------------------------------------------------------------------

EXPORT_HEADERS = [
    "Stream_Cv", "Stream_Date", "Stream_title", "Stream_EnterDate", "Stream_Remark", "Stream_Alltitle", "Stream_CVSign", "Stream_Planform", "Stream_MEGALinks",
    "Stream_telegram_Link", "Stream_MovieSize", "Stream_m4aSize",
]
# Each import replaces the times it wrote, so the tables show which import wrote a row, and the
# values that depend on where the files are.
MASKED_COLUMNS = [
    ("imports", "started_at"), ("imports", "finished_at"), ("import_errors", "created_at"), ("actor_favorites", "created_at"),
    *(("record_groups", column) for column in ("first_imported_at", "last_seen_at", "updated_at", "deleted_at")),
    *(("download_links", column) for column in ("first_seen_at", "last_seen_at", "deleted_at")),
]
FIXED_VALUES = ["UPDATE imports SET source_path = '', source_file_size = 0", "UPDATE schema_meta SET updated_at = ''"]
FAVORITE = "INSERT OR IGNORE INTO actor_favorites SELECT id, '' FROM actors WHERE name = '{}'"


def _links(*names: str, size: int = 1024) -> str:
    """MEGA JSON for files such as ``a.mp4``. The URL depends only on the part before the dot."""
    items = [{"MEGALinks": f"https://example.invalid/file/{name.partition('.')[0]}", "Size": size, "FileNames": f"[Actor]{name}"} for name in names]
    return json.dumps({"MEGALinks": items}, ensure_ascii=False)


def _row(name: str, *links: str, **values: object) -> Row:
    """A valid row. The keyword arguments are headers without ``Stream_``."""
    row: Row = {
        "Stream_Cv": "Actor A", "Stream_Date": "2026-01-02", "Stream_title": name, "Stream_EnterDate": "2026/1/3", "Stream_Alltitle": f"[Actor A][{name}]",
        "Stream_CVSign": "46024 - Actor A", "Stream_Planform": "Source A", "Stream_MEGALinks": _links(*links), "Stream_telegram_Link": "{}",
        "Stream_MovieSize": "1.5 GB", "Stream_m4aSize": "512 MB",
    }
    return row | {f"Stream_{name}": value for name, value in values.items()}


def _cell(reference: str, value: object) -> str:
    match value:
        case None:
            return ""
        case str():
            return f'<c r="{reference}" t="inlineStr"><is><t>{escape(value)}</t></is></c>'
        case datetime():
            return f'<c r="{reference}" s="1"><v>{(value - datetime(1899, 12, 30)).days}</v></c>'
        case bool():
            return f'<c r="{reference}" t="b"><v>{int(value)}</v></c>'
        case _:
            return f'<c r="{reference}"><v>{value}</v></c>'


def _export(*rows: Row, headers: list[str] = EXPORT_HEADERS) -> Parts:
    table: list[list[object]] = [list(headers), *([{key.upper(): value for key, value in row.items()}.get(header.upper()) for header in headers] for row in rows)]
    lines = []
    for number, line in enumerate(table, 1):
        cells = "".join(_cell(f"{get_column_letter(column)}{number}", value) for column, value in enumerate(line, 1))
        lines.append(f'<row r="{number}">{cells}</row>' if cells else "")
    return {SHEET: _sheet("".join(lines), f"A1:{get_column_letter(len(headers))}{len(table)}")}


def _step(name: str, parts: Parts, *sql: str) -> dict[str, object]:
    return {"name": name, "parts": parts, "sql": list(sql)}


STABLE = [_row("Stable", "stable.mp4", "stable2.m4a", Remark="note"), _row("No links", Cv="Actor B", Planform=None, MovieSize=None, m4aSize=None)]
BAD_ROWS = [
    _row("No actor", "bad", Cv=" "), _row(" ", "bad"), _row("No upload title", "bad", Alltitle=None), _row("No JSON", MEGALinks=None),
    _row("Bad date", "bad", Date=" 2026-02-30 ", EnterDate="bad"), _row("Bad entry date", "bad", EnterDate="26-01-02"), _row("Number as date", "bad", Date=20261301),
    _row("Bad JSON", MEGALinks="{not json"), _row("Bad root", MEGALinks="[]"), _row("Bad list", MEGALinks="{}"), _row("Bad item", MEGALinks='{"MEGALinks": ["text"]}'),
    _row("No URL", MEGALinks='{"MEGALinks": [{"Size": 1}]}'), _row("Bad size", MEGALinks=_item(Size='"big"')), _row("Negative size", MEGALinks=_item(Size="-5")),
]

CURATED_IMPORTS = [
    _step(
        "first import",
        _export(
            *STABLE,
            _row("Japanese date", "ja.mp4", Date="2026年1月2日", EnterDate=None, MovieSize="unreadable"),
            {},
            _row("Typed cells", "typed.zip", Date=datetime(2026, 1, 2), EnterDate=20260103, Remark=5, CVSign=1.5, Planform=True, m4aSize=None),
            _row("Merged", "merged1.mp4", "both.mp4", Remark="first"),
            _row(" MERGED ", "merged2.mp4", "both.mp4", Alltitle="[actor a][merged]", Remark="second"),
            _row("Repeats", "repeat.mp4", "stable.mp4", "repeat.mp4", "own.mp4"),
            _row("Only repeats", "stable.mp4", "ja.mp4"),
            _row("Whitespace", "space.mp4", Cv="  Actor\u3000B ", Remark="\t", Planform=" ß Source "),
            _row("Moves", "move1.mp4", "move2.mp4", "move3.mp4", Cv="Actor C", Planform="Source C"),
            _row("Goes", "goes.mp4", Cv="Gone", Planform="Gone Source"),
            _row("Liked goes", "liked.mp4", Cv="Liked"),
        ),
    ),
    _step("same rows and bad rows", _export(*STABLE, *BAD_ROWS), FAVORITE.format("Liked")),
    _step(
        "returning rows and new columns",
        _export(
            _row("Goes", "goes.mp4", Cv="Gone", Planform="Gone Source"),
            *STABLE,
            _row("Moves", "move3.mp4", "move1.mp4", "move2.mp4", Cv="Actor C", Planform="Source C"),
            _row("Only repeats", "other.mp4") | {"Stream_New": "x"},
            headers=[*EXPORT_HEADERS[::-1], "Stream_New", " Other "],
        ),
    ),
    _step(
        "edited metadata",
        _export(
            _row("Stable, renamed", "stable.mp4", "stable2.m4a", Remark=None, Planform="Source B", Date=None),
            _row("No links", Cv="Actor B", Planform="Source A", MovieSize="1 KB", m4aSize=None),
            _row("Moves", "move3.zip", "move1.mp4", "move2.mp4", Cv="Actor D", Planform=None),
            _row("Goes", "goes.mp4", Cv="Gone", Planform="Gone Source", MEGALinks=_links("goes.mp4", size=2048)),
            headers=[header.upper() for header in EXPORT_HEADERS if header != "Stream_telegram_Link"],
        ),
    ),
    _step(
        "links split between rows",
        _export(
            # Both rows own one URL of the group "Moves", and the first row takes it.
            _row("Part one", "move1.mp4", "new1.mp4"),
            _row("Part two", "move3.mp4"),
            # The row owns one URL of each of two groups, and takes the one with the lower id.
            _row("Joined", "goes.mp4", "stable2.m4a"),
            _row("No links", Cv="Actor B", Planform="Source A"),
        ),
    ),
    _step(
        "rows with new links",
        _export(
            _row("Part one", "new2.mp4"),
            _row("Part two"),
            _row("Stable", "new3.mp4"),
            _row("Moves", "new4.mp4", Cv="Actor D", Planform=None),
        ),
    ),
    _step("no valid rows", _export(*BAD_ROWS)),
    _step("no rows", _export()),
    _step("missing columns", _export(headers=[header for header in EXPORT_HEADERS if header not in ("Stream_Cv", "Stream_m4aSize")])),
    _step("repeated column", _export(headers=[*EXPORT_HEADERS, "Stream_Cv"])),
    _step("repeated column in another case", _export(headers=[*EXPORT_HEADERS, "STREAM_CV"])),
    _step("empty sheet", {SHEET: _sheet("", "A1")}),
    _step("empty first row", {SHEET: _sheet('<row r="3"><c r="A3"><v>1</v></c></row>')}),
    _step("everything returns", _export(*STABLE, _row("Part one", "move1.mp4"), _row("Moves", "move2.mp4", "move3.mp4", Cv="Actor C", Planform="Source C"))),
]


def random_imports(seed: int, count: int) -> list[dict[str, object]]:
    """Imports of random edits. Few names and URLs make shared links and equal source keys common."""
    rng = random.Random(seed)

    def random_row() -> Row:
        links = rng.sample("abcdefghijklmnop", rng.choice([0, 1, 1, 2, 3, 4]))
        return _row(
            rng.choice(["One", "Two", "Three", "Four"]), *(link + rng.choice([".mp4", ".mp4", ".zip", ""]) for link in links),
            Cv=rng.choice(["Actor A", "actor a", "Actor B"]), Planform=rng.choice(["Source A", "Source B", None]), Remark=rng.choice([None, "note"]),
        )

    rows = [random_row() for _ in range(8)]
    steps = []
    for number in range(count):
        for _ in range(rng.randint(0, 5)):
            match rng.randint(0, 5):
                case 0 | 1:
                    rows.insert(rng.randint(0, len(rows)), random_row())
                case 2 if len(rows) > 1:
                    rows.pop(rng.randrange(len(rows)))
                case 3:
                    rows[rng.randrange(len(rows))] |= {key: random_row()[key] for key in rng.sample(["Stream_MEGALinks", "Stream_title", "Stream_Planform"], 1)}
                case 4:
                    rng.shuffle(rows)
                case 5:
                    rows.insert(rng.randint(0, len(rows)), dict(rng.choice(rows)))
        steps.append(_step(f"random {seed}, import {number + 1}", _export(*rows), *rng.sample([FAVORITE.format("Actor B"), "DELETE FROM actor_favorites"], rng.choice([0, 0, 1]))))
    return steps


def _import(path: Path) -> dict[str, object]:
    events: list[list[object]] = []
    try:
        result = app_module.RecordTreeApp().import_file(path, lambda event: events.append([event.phase, event.completed_rows, event.total_rows]))
    except RecordTreeError as error:
        return {"error": {"type": type(error).__name__, "message": str(error)}, "events": events}
    summary = asdict(result) | {"source_path": result.source_path.name}
    if result.error_csv_path is not None:
        summary["error_csv_path"] = result.error_csv_path.relative_to(Path.cwd()).as_posix()
    return {"result": summary, "events": events}


def _mask(conn: sqlite3.Connection, number: int) -> None:
    with db.transaction(conn):
        for table, column in MASKED_COLUMNS:
            conn.execute(f"UPDATE {table} SET {column} = ? WHERE {column} NOT LIKE 'import %'", (f"import {number}",))
        for statement in FIXED_VALUES:
            conn.execute(statement)


def run_imports(steps: list[dict[str, Any]], tables: Callable[[sqlite3.Connection], list[object]]) -> Iterator[dict[str, object]]:
    """Runs a sequence of imports in the working directory and yields each step with its outcome."""
    for number, step in enumerate(steps, start=1):
        path = Path(f"import{number}.xlsx")
        write_workbook(path, step["parts"])
        app_module.RecordTreeApp().init()
        conn = db.connect(Path("config/recordtree.sqlite3"))
        try:
            with db.transaction(conn):
                for statement in step["sql"]:
                    conn.execute(statement)
            outcome = _import(path)
            _mask(conn, number)
            yield {**step, **outcome, "tables": tables(conn)[1:]}
        finally:
            conn.close()


def import_sections(tables: Callable[[sqlite3.Connection], list[object]]) -> dict[str, object]:
    return {
        "parts": PARTS,
        "masked_columns": [list(item) for item in MASKED_COLUMNS],
        "fixed_values": FIXED_VALUES,
        "mega_json": [_mega_json(text) for text in MEGA_JSON],
        "imports": list(run_imports(CURATED_IMPORTS, tables)),
    }
