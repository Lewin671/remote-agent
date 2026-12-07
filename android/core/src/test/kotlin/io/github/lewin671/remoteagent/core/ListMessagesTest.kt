package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.assertMessageEquals as assertEquals

import org.junit.Test

class ListMessagesTest {
    @Test fun theSameDeferredValueRendersInBothLanguagesWithoutChangingRawContent() {
        assertEquals("运行中", UiMessages.listStateRunning().messageText().testText())
        assertEquals("Running", UiMessages.listStateRunning().messageText().testText("en"))
        assertEquals("Unknown project", listProjectName("").testText("en"))
    }
}
