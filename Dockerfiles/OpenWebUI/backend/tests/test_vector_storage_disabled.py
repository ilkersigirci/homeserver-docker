"""Chat file lifecycle and local indexing when only gateway knowledge is enabled."""

import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

from fastapi import HTTPException
from open_webui.retrieval.vector import factory
from open_webui.routers import files, knowledge, memories, retrieval


class LocalVectors(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        for module in (factory, files, retrieval):
            self.enterContext(patch.object(module, "ENABLE_VECTOR_DB", False))
        self.events = self.enterContext(patch.object(files, "publish_event", AsyncMock()))
        self.storage = self.enterContext(patch.object(files, "Storage", Mock()))
        self.vectors = self.enterContext(patch.object(files, "ASYNC_VECTOR_DB_CLIENT", AsyncMock()))

    async def delete_upload(self):
        user = SimpleNamespace(id="one")
        file = SimpleNamespace(user_id=user.id, filename="doc.txt", path="one/doc.txt")
        with (
            patch.object(files.Files, "get_file_by_id", AsyncMock(return_value=file)),
            patch.object(files.Files, "delete_file_by_id", AsyncMock(return_value=True)),
            patch.object(files.Knowledges, "get_knowledges_by_file_id", AsyncMock(return_value=[SimpleNamespace(id="kb")])),
            patch.object(files.Knowledges, "remove_file_from_knowledge_by_id", AsyncMock()) as detach,
        ):
            await files.delete_file_by_id(None, "doc", user=user, db=None)
        detach.assert_awaited_once_with("kb", "doc", db=None)
        self.storage.delete_file.assert_called_once_with(file.path)
        self.events.assert_awaited_once()

    async def test_single_delete_preserves_storage_and_events(self):
        await self.delete_upload()
        self.assertFalse(self.vectors.mock_calls)

    async def test_bulk_delete_does_not_initialize_the_vector_backend(self):
        with patch.object(files.Files, "delete_all_files", AsyncMock(return_value=True)):
            await files.delete_all_files(None, user=None, db=None)
        self.storage.delete_all_files.assert_called_once_with()
        self.events.assert_awaited_once()
        self.assertFalse(self.vectors.mock_calls)

    async def test_configured_backends_still_clean_both_collections(self):
        with patch.object(files, "ENABLE_VECTOR_DB", True):
            self.vectors.has_collection.return_value = True
            await self.delete_upload()
        self.vectors.delete.assert_awaited_once_with(collection_name="kb", filter={"file_id": "doc"})
        self.vectors.delete_collection.assert_awaited_once_with(collection_name="file-doc")

    async def test_no_client_or_index_job_is_created(self):
        with patch.object(factory.Vector, "get_vector") as create:
            with self.assertRaises(HTTPException) as error:
                factory.get_vector_db_client()
            self.assertEqual(error.exception.status_code, 409)
            create.assert_not_called()
        listing = await retrieval.get_vector_collections(user=None)
        self.assertFalse(listing["supported"])
        await knowledge.check_local_knowledge(SimpleNamespace(method="GET"))
        for call in (
            knowledge.check_local_knowledge(SimpleNamespace(method="POST")),
            memories.reindex_memory_vectors(None, user=None),
            retrieval.start_reindex(None, user=None),
            retrieval.process_files_batch(None, None, user=None),
        ):
            with self.assertRaises(HTTPException) as error:
                await call
            self.assertEqual(error.exception.status_code, 409)
