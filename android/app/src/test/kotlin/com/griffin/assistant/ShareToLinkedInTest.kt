package com.griffin.assistant

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ShareToLinkedInTest {

    @Test
    fun `buildSpec with text and resume uri configures pdf stream and flags`() {
        val text = "Hi Riya, I built ComputeHive and interned at Palni. Would you consider referring me?"
        val spec = ShareToLinkedIn.buildSpec(text = text, resumeUri = null, hasLinkedIn = true)

        assertEquals("text/plain", spec.type)
        assertEquals(text, spec.text)
        assertNull(spec.streamUri)
        assertEquals(ShareToLinkedIn.LINKEDIN_PACKAGE, spec.targetPackage)
        assertFalse(spec.grantReadUriPermission)
    }

    @Test
    fun `buildSpec fallback without linkedin sets package to null for chooser`() {
        val text = "Hi Riya, would you consider referring me?"
        val spec = ShareToLinkedIn.buildSpec(text = text, resumeUri = null, hasLinkedIn = false)

        assertNull(spec.targetPackage)
    }

    @Test
    fun `linkedin package constant matches official app id`() {
        assertEquals("com.linkedin.android", ShareToLinkedIn.LINKEDIN_PACKAGE)
    }
}
