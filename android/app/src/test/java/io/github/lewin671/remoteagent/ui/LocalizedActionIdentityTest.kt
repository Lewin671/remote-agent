package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.*
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import io.github.lewin671.remoteagent.core.*
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = android.app.Application::class)
class LocalizedActionIdentityTest {
    @get:Rule val resources = SessionMessageContextRule()
    @get:Rule val ui = createComposeRule()
    @Test fun changingLocaleWhileConfirmingDoesNotRequireASecondConsentForTheSameRisk() {
        var locale by mutableStateOf("zh-CN")
        var exits = 0
        var vm by mutableStateOf(io.github.lewin671.remoteagent.core.proto.ExitConfirmView.getDefaultInstance())
        ui.setContent { RaTheme(ThemeMode.LIGHT) { CompositionLocalProvider(LocalMessageLocale provides locale) {
            Column {
                AccountExitActionContent(
                    exitView = vm,
                    onRequestExit = {
                        vm = io.github.lewin671.remoteagent.core.proto.ExitConfirmView.newBuilder()
                            .setIntent(io.github.lewin671.remoteagent.core.proto.ExitIntentKind.EXIT_INTENT_KIND_LEAVE_ACCOUNT)
                            .setStep(io.github.lewin671.remoteagent.core.proto.ExitConfirmStep.EXIT_CONFIRM_STEP_AWAITING_CONFIRM)
                            .setShowDialog(true)
                            .setCanConfirm(true)
                            .setCanDismiss(true)
                            .setTitle(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setKey("security.exit_and_delete_local_keys"))
                            .setConfirmLabel(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setKey("security.exit"))
                            .setWarningBody(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setKey("security.exiting_deletes_local_keys_you_will_need_to_pair"))
                            .build()
                    },
                    onConfirmExit = { if (it) exits++ },
                )
            }
        } } }
        ui.onNodeWithText(messageTextForTest(UiMessages.settingsExitAndDeleteLocalKeys())).performClick()
        ui.runOnIdle { locale = "en" }
        ui.onNodeWithText(messageTextForTest(UiMessages.securityExit(), "en")).performClick()
        ui.runOnIdle { assertEquals(1, exits) }
    }
}
