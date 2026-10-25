from __future__ import annotations

from pathlib import Path

from pydantic import BaseModel, Field

from recordtree.config import DEFAULT_MAX_CONCURRENT_DOWNLOADS, MAX_CONCURRENT_DOWNLOADS


class DownloadPlanRequest(BaseModel):
    include_par2: bool = False
    types: str | list[str] | None = None
    output: str | None = None
    only_undownloaded: bool = False
    link_ids: list[int] | None = None

    def types_text(self) -> str | None:
        if self.types is None:
            return None
        if isinstance(self.types, str):
            return self.types
        return ",".join(self.types)

    def output_path(self) -> Path | None:
        if self.output is None or not self.output.strip():
            return None
        return Path(self.output)


class DownloadRequest(DownloadPlanRequest):
    record_id_or_key: str


class ActorDownloadRequest(BaseModel):
    actor_id: int
    count: int = 3
    include_par2: bool = False
    types: str | list[str] | None = None
    output: str | None = None

    def types_text(self) -> str | None:
        if self.types is None:
            return None
        if isinstance(self.types, str):
            return self.types
        return ",".join(self.types)

    def output_path(self) -> Path | None:
        if self.output is None or not self.output.strip():
            return None
        return Path(self.output)


class MegaLoginRequest(BaseModel):
    email: str
    password: str
    auth_code: str | None = None


class SettingsDownloadRequest(BaseModel):
    max_concurrent_downloads: int = Field(default=DEFAULT_MAX_CONCURRENT_DOWNLOADS, strict=True, ge=1, le=MAX_CONCURRENT_DOWNLOADS)
    folder_template: str
    safety_margin_percent: int
    minimum_free_space_mb: int
    include_par2_by_default: bool


class SettingsUpdateRequest(BaseModel):
    download: SettingsDownloadRequest
