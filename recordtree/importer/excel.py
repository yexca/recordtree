from __future__ import annotations

from collections.abc import Iterator
from pathlib import Path

from openpyxl import load_workbook

from recordtree.exceptions import ImportRowError, ValidationError
from recordtree.models import ImportRecord
from recordtree.normalizers import clean_text, normalize_date
from recordtree.sizes import parse_size_text

from .parsers import parse_mega_json


# Every one of these columns must be present.
EXPORT_HEADERS = {
    "actor_raw": "Stream_Cv",
    "delivery_date": "Stream_Date",
    "title": "Stream_title",
    "entry_date": "Stream_EnterDate",
    "note": "Stream_Remark",
    "upload_title": "Stream_Alltitle",
    "duplicate_search_raw": "Stream_CVSign",
    "source_name": "Stream_Planform",
    "mega_json": "Stream_MEGALinks",
    "video_size": "Stream_MovieSize",
    "audio_size": "Stream_m4aSize",
}

# Fields that need a value in every row.
REQUIRED_FIELDS = ("actor_raw", "title", "upload_title", "mega_json")

_FIELDS_BY_HEADER = {header.casefold(): field for field, header in EXPORT_HEADERS.items()}
# Export columns that are recognized but not imported, so they are not reported as extra.
_UNUSED_HEADERS = frozenset({"Stream_telegram_Link".casefold()})


class ExcelImporter:
    def __init__(self) -> None:
        self.extra_columns: tuple[str, ...] = ()

    def count_records(self, path: Path) -> int:
        workbook = load_workbook(path, read_only=True, data_only=True)
        try:
            sheet = workbook.active
            if sheet.max_row is None:
                return 0
            return max(sheet.max_row - 1, 0)
        finally:
            workbook.close()

    def iter_records(self, path: Path) -> Iterator[ImportRecord | ImportRowError]:
        workbook = load_workbook(path, read_only=True, data_only=True)
        try:
            sheet = workbook.active
            # The size that a sheet declares can be too small. An unread row would remove its record.
            sheet.reset_dimensions()
            rows = sheet.iter_rows(values_only=True)
            try:
                header_row = next(rows)
            except StopIteration as error:
                raise ValidationError("Workbook has no header row.") from error
            mapping, self.extra_columns = _build_header_mapping(header_row)
            for row_number, values in enumerate(rows, start=2):
                if _row_is_empty(values):
                    continue
                try:
                    yield _parse_row(values, mapping, row_number)
                except ImportRowError as error:
                    yield error
        finally:
            workbook.close()


def _build_header_mapping(header_row: tuple[object, ...]) -> tuple[dict[str, int], tuple[str, ...]]:
    seen: set[str] = set()
    mapping: dict[str, int] = {}
    extras: list[str] = []
    for index, raw_header in enumerate(header_row):
        header = clean_text(raw_header)
        if header is None:
            continue
        if header in seen:
            raise ValidationError(f"Duplicate Excel header: {header}")
        seen.add(header)
        field = _FIELDS_BY_HEADER.get(header.casefold())
        if field is None:
            if header.casefold() not in _UNUSED_HEADERS:
                extras.append(header)
            continue
        if field in mapping:
            raise ValidationError(f"Duplicate Excel header for field {field}: {header}")
        mapping[field] = index

    missing = [header for field, header in EXPORT_HEADERS.items() if field not in mapping]
    if missing:
        raise ValidationError(f"Missing required Excel columns: {', '.join(missing)}")
    return mapping, tuple(extras)


def _parse_row(values: tuple[object, ...], mapping: dict[str, int], row_number: int) -> ImportRecord:
    def value(field: str) -> object | None:
        index = mapping[field]
        return values[index] if index < len(values) else None

    def date_value(field: str) -> str | None:
        try:
            return normalize_date(value(field))
        except ValidationError as error:
            raise ImportRowError(
                "date_invalid",
                str(error),
                row_number=row_number,
                raw_value=value(field),
            ) from error

    for field in REQUIRED_FIELDS:
        if clean_text(value(field)) is None:
            raise ImportRowError(
                "required_field_missing",
                f"Required field is missing: {field}",
                row_number=row_number,
                raw_value=field,
            )

    delivery_date = date_value("delivery_date")
    entry_date = date_value("entry_date")
    video_size = clean_text(value("video_size"))
    audio_size = clean_text(value("audio_size"))
    links = parse_mega_json(value("mega_json"), row_number)
    return ImportRecord(
        actor_raw=clean_text(value("actor_raw")) or "",
        delivery_date=delivery_date,
        title=clean_text(value("title")) or "",
        entry_date=entry_date,
        note=clean_text(value("note")),
        upload_title=clean_text(value("upload_title")) or "",
        duplicate_search_raw=clean_text(value("duplicate_search_raw")),
        source_name=clean_text(value("source_name")) or "",
        size_raw=_combined_size_text(video_size, audio_size),
        size_bytes=_combined_size_bytes(video_size, audio_size),
        source_row_number=row_number,
        links=links,
    )


def _combined_size_text(video: str | None, audio: str | None) -> str | None:
    parts = [f"{label} {size}" for label, size in (("video", video), ("audio", audio)) if size is not None]
    return ", ".join(parts) or None


def _combined_size_bytes(video: str | None, audio: str | None) -> int | None:
    """Adds the sizes that are present; a size that cannot be read leaves the total unknown."""
    sizes = [parse_size_text(size) for size in (video, audio) if size is not None]
    if not sizes or None in sizes:
        return None
    return sum(sizes)


def _row_is_empty(values: tuple[object, ...]) -> bool:
    return all(clean_text(value) is None for value in values)
