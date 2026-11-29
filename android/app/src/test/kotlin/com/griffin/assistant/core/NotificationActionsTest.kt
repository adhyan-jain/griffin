package com.griffin.assistant.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class NotificationActionsTest {

    private class FakeBackend : NotificationActions.Backend {
        val calls = mutableListOf<String>()
        var cursorRefreshes = 0
        var nextError: Throwable? = null

        override fun decideApproval(id: String, approved: Boolean, editedText: String?) {
            nextError?.let { throw it }
            calls += "decide:$id:$approved:${editedText.orEmpty()}"
        }

        override fun respondRoadblock(id: String, answer: String, via: String) {
            nextError?.let { throw it }
            calls += "roadblock:$id:$answer:$via"
        }

        override fun refreshOutboxCursor() {
            cursorRefreshes++
        }
    }

    private class FakeHttpError(val status: Int, msg: String) : Exception(msg)

    @Test
    fun approvalNoticeBuildsExpectedActionsAndPendingIntentFlags() {
        val notice = OutboxNotice("n1", 10L, "approval", "app-1", "Email YC", "Draft body", "HIGH", "")
        val specs = NotificationActions.buildSpecs(notice)

        assertEquals(listOf("Approve", "Decline", "Reply", "Listen"), specs.map { it.label })

        val reply = specs.first { it.usesRemoteInput }
        assertEquals(NotificationActions.ACTION_REPLY, reply.action)
        assertTrue((reply.pendingIntentFlags and NotificationActions.FLAG_MUTABLE) != 0)
        assertEquals(0, reply.pendingIntentFlags and NotificationActions.FLAG_IMMUTABLE)

        for (nonReply in specs.filterNot { it.usesRemoteInput }) {
            assertTrue((nonReply.pendingIntentFlags and NotificationActions.FLAG_IMMUTABLE) != 0)
            assertEquals(0, nonReply.pendingIntentFlags and NotificationActions.FLAG_MUTABLE)
        }
    }

    @Test
    fun roadblockNoticeCapsOptionsAtThreePlusMutableReply() {
        val notice = OutboxNotice("n2", 11L, "roadblock", "rb-1", "Which region?", "Pick one", "HIGH", "")
        val specs = NotificationActions.buildSpecs(notice, listOf("us-east-1", "us-west-2", "eu-west-1", "ap-south-1"))

        assertEquals(4, specs.size)
        assertEquals(listOf("us-east-1", "us-west-2", "eu-west-1", "Reply"), specs.map { it.label })
        assertTrue(specs.last().usesRemoteInput)
        assertTrue((specs.last().pendingIntentFlags and NotificationActions.FLAG_MUTABLE) != 0)
        assertTrue((specs.first().pendingIntentFlags and NotificationActions.FLAG_IMMUTABLE) != 0)
    }

    @Test
    fun parseRemoteInputTextTrimsAndRejectsBlank() {
        assertNull(NotificationActions.parseRemoteInputText(null))
        assertNull(NotificationActions.parseRemoteInputText("   "))
        assertEquals("Updated draft", NotificationActions.parseRemoteInputText("  Updated draft \n"))
    }

    @Test
    fun executeHandlesApproveDeclineEditAndRoadblock() {
        val backend = FakeBackend()

        val approveOut = NotificationActions.execute(
            NotificationActions.ACTION_APPROVE, "app-1", "approval", null, null, backend,
        ) { 0 }
        assertTrue(approveOut.success)
        assertEquals("Approved ✓", approveOut.statusText)

        val declineOut = NotificationActions.execute(
            NotificationActions.ACTION_DECLINE, "app-2", "approval", null, null, backend,
        ) { 0 }
        assertTrue(declineOut.success)
        assertEquals("Declined", declineOut.statusText)

        val editOut = NotificationActions.execute(
            NotificationActions.ACTION_REPLY, "app-3", "approval", "New text here", null, backend,
        ) { 0 }
        assertTrue(editOut.success)
        assertEquals("Edited & Approved ✓", editOut.statusText)

        val optOut = NotificationActions.execute(
            NotificationActions.ACTION_OPTION, "rb-1", "roadblock", null, "Multi-AZ", backend,
        ) { 0 }
        assertTrue(optOut.success)
        assertEquals("Answered: Multi-AZ ✓", optOut.statusText)

        assertEquals(
            listOf(
                "decide:app-1:true:",
                "decide:app-2:false:",
                "decide:app-3:true:New text here",
                "roadblock:rb-1:Multi-AZ:android",
            ),
            backend.calls,
        )
        assertEquals(4, backend.cursorRefreshes)
    }

    @Test
    fun executeHandles409ConflictAndGenericErrors() {
        val backend = FakeBackend()
        backend.nextError = FakeHttpError(409, "conflict")

        val conflictOut = NotificationActions.execute(
            NotificationActions.ACTION_APPROVE, "app-9", "approval", null, null, backend,
        ) { (it as? FakeHttpError)?.status ?: 0 }
        assertFalse(conflictOut.success)
        assertEquals("Already decided", conflictOut.statusText)
        assertEquals(1, backend.cursorRefreshes)

        backend.nextError = FakeHttpError(500, "Server exploded")
        val errOut = NotificationActions.execute(
            NotificationActions.ACTION_APPROVE, "app-10", "approval", null, null, backend,
        ) { (it as? FakeHttpError)?.status ?: 0 }
        assertFalse(errOut.success)
        assertEquals("Server exploded", errOut.statusText)
        assertEquals(1, backend.cursorRefreshes)
    }
}
