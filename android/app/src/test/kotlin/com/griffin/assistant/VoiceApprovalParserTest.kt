package com.griffin.assistant

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VoiceApprovalParserTest {

    @Test
    fun recognizesReadMyApprovalsTriggers() {
        assertTrue(VoiceApprovalParser.isReadApprovalsTrigger("read my approvals"))
        assertTrue(VoiceApprovalParser.isReadApprovalsTrigger("  Read Approvals "))
        assertTrue(VoiceApprovalParser.isReadApprovalsTrigger("check my approvals"))
        assertFalse(VoiceApprovalParser.isReadApprovalsTrigger("send email to mom"))
    }

    @Test
    fun parsesVoiceApprovalCommandsIncludingEditTo() {
        assertEquals(VoiceApprovalParser.Command.Approve, VoiceApprovalParser.parseCommand("approve"))
        assertEquals(VoiceApprovalParser.Command.Decline, VoiceApprovalParser.parseCommand("decline"))
        assertEquals(VoiceApprovalParser.Command.Skip, VoiceApprovalParser.parseCommand("skip"))
        assertEquals(VoiceApprovalParser.Command.Repeat, VoiceApprovalParser.parseCommand("repeat"))

        val edit = VoiceApprovalParser.parseCommand("edit to Hi Sam, attaching my resume here.")
        assertEquals(
            VoiceApprovalParser.Command.EditTo("Hi Sam, attaching my resume here."),
            edit,
        )
    }

    @Test
    fun formatsPromptAndConfirmation() {
        val item = ApprovalItem(
            id = "a1",
            taskId = "t1",
            actionType = "EMAIL",
            summary = "Send referral follow-up",
            recipient = "ycombinator.com",
        )
        val prompt = VoiceApprovalParser.formatPrompt(item)
        assertTrue(prompt.contains("Pending email to ycombinator.com: Send referral follow-up"))

        val conf = VoiceApprovalParser.formatConfirmation("Approved", item)
        assertEquals("Approved: email to ycombinator.com.", conf)
    }

    @Test
    fun parsesApprovalsAndRoadblocksJson() {
        val approvalsJson = """
            {"success":true,"data":[
              {"id":"app-1","task_id":"t-1","action_type":"EMAIL","summary":"Follow up","action_payload":{"to":"hr@acme.com"}}
            ]}
        """.trimIndent()
        val approvals = parseApprovals(approvalsJson)
        assertEquals(1, approvals.size)
        assertEquals("hr@acme.com", approvals[0].recipient)

        val roadblocksJson = """
            {"success":true,"data":{"roadblocks":[
              {"id":"rb-1","task_id":"t-2","question":"Single or multi-AZ?","options":["Single-AZ","Multi-AZ"],"allows_custom_input":true}
            ]}}
        """.trimIndent()
        val roadblocks = parseRoadblocks(roadblocksJson)
        assertEquals(1, roadblocks.size)
        assertEquals(listOf("Single-AZ", "Multi-AZ"), roadblocks[0].options)
    }
}
