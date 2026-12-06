package io.github.lewin671.remoteagent.ui

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.github.lewin671.remoteagent.core.proto.AccountSecurityPendingOpView
import io.github.lewin671.remoteagent.core.proto.AccountSecurityViewModel
import io.github.lewin671.remoteagent.core.proto.ClientDetailViewModel
import io.github.lewin671.remoteagent.core.proto.DeviceManagementActionKind
import io.github.lewin671.remoteagent.core.proto.DeviceManagementActionState
import io.github.lewin671.remoteagent.core.proto.DeviceManagementActionStatus
import io.github.lewin671.remoteagent.core.proto.MachineManagementActionsView
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/** Removing a device is one confirmation that names it and says what is deleted. */
@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class RemovalConfirmationTest {
    @get:Rule val batchCResources = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()
    @get:Rule val ui = createComposeRule()

    @Test
    fun clientRenameAndRemoveRenderCoreViewModelStates() {
        var removed = 0
        var onRemovedCount = 0
        var clearRenameErrors = 0
        var renamedTo: Pair<String, Boolean>? = null
        val baseVm = ClientDetailViewModel.newBuilder()
            .setFound(true)
            .setDeviceId("cli-1")
            .setDisplayName("我的 iPad")
            .setDefaultName("iPad")
            .setCustomName("我的 iPad")
            .setCanRename(true)
            .setCanRemove(true)
            .setRemoveLabel(CoreText.newBuilder().setKey("security.remove_device"))
            .setRemoveConfirmTitle(CoreText.newBuilder().setLiteral("移除 我的 iPad？"))
            .setRemoveConfirmText(CoreText.newBuilder().setKey("security.removal_immediately_stops_remote_access_from_this_device_the"))
            .build()
        val vmState = mutableStateOf(baseVm)
        val globalActionState = mutableStateOf(DeviceManagementActionState.getDefaultInstance())
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(
                    LocalNav provides Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {}),
                ) {
                    ClientScreenContent(
                        vm = vmState.value,
                        globalDeviceAction = globalActionState.value,
                        onRename = { name, restoreDefault -> renamedTo = name to restoreDefault },
                        onClearRenameError = { clearRenameErrors++ },
                        onRemove = { removed++ },
                        onRemoved = { onRemovedCount++ },
                    )
                }
            }
        }

        // Rename dialog stays open while saving/failed and renders Core's renameError directly.
        ui.onNodeWithText("名称").performClick()
        ui.onNodeWithText("保存").assertExists().performClick()
        assertEquals("我的 iPad" to false, renamedTo)
        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setRenameSaving(true).build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("保存中…").assertIsDisplayed().assertIsNotEnabled()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder()
                .setRenameSaving(false)
                .setRenameError(CoreText.newBuilder().setLiteral("network error"))
                .build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("保存").assertIsDisplayed()
        ui.onNodeWithText("network error").assertIsDisplayed()

        // Canceling rename dialog clears rename error.
        val clearBeforeCancel = clearRenameErrors
        ui.onNodeWithText("取消").performClick()
        assertEquals(clearBeforeCancel + 1, clearRenameErrors)

        // Re-open and succeed.
        ui.onNodeWithText("名称").performClick()
        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setRenameSuccessSeq(1L).build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("保存").assertDoesNotExist()

        // Global device_action busy on another device disables removal here too.
        ui.runOnUiThread {
            globalActionState.value = DeviceManagementActionState.newBuilder()
                .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_REMOVE_DEVICE)
                .setDeviceId("other-dev")
                .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_BUSY)
                .setSeq(1L)
                .build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("移除设备…").performClick()
        ui.onNodeWithText("移除 我的 iPad？").assertDoesNotExist()

        ui.runOnUiThread {
            globalActionState.value = DeviceManagementActionState.getDefaultInstance()
        }
        ui.waitForIdle()

        // Remove confirmation dispatches onRemove; device_action drives busy, failed, and succeeded.
        ui.onNodeWithText("移除设备…").performClick()
        ui.onNodeWithText("移除 我的 iPad？").assertExists()
        ui.onNodeWithText("移除").performClick()
        assertEquals(1, removed)
        ui.onNodeWithText("移除 我的 iPad？").assertDoesNotExist()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setDeviceAction(
                DeviceManagementActionState.newBuilder()
                    .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_REMOVE_DEVICE)
                    .setDeviceId("cli-1")
                    .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_BUSY)
                    .setSeq(1L),
            ).build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("移除设备…").performClick()
        ui.onNodeWithText("移除 我的 iPad？").assertDoesNotExist()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setDeviceAction(
                DeviceManagementActionState.newBuilder()
                    .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_REMOVE_DEVICE)
                    .setDeviceId("cli-1")
                    .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_FAILED)
                    .setErrorText(CoreText.newBuilder().setLiteral("remove failed"))
                    .setSeq(1L),
            ).build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("remove failed").performScrollTo().assertIsDisplayed()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setDeviceAction(
                DeviceManagementActionState.newBuilder()
                    .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_REMOVE_DEVICE)
                    .setDeviceId("cli-1")
                    .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED)
                    .setSeq(1L),
            ).build()
        }
        ui.waitForIdle()
        assertEquals(1, onRemovedCount)
    }

    @Test
    fun machineDeleteRecordsAndRemoveRenderDeviceActionState() {
        var deletedRecords = 0
        var onRemovedCount = 0
        val baseVm = MachineSettingsViewModel.newBuilder()
            .setFound(true)
            .setMachineId("mac-1")
            .setName("工作站")
            .setShortId("…mac1")
            .setIsManager(true)
            .setAppOnline(true)
            .setManagement(MachineManagementActionsView.newBuilder().setCanDeleteRecords(true))
            .build()
        val vmState = mutableStateOf(baseVm)
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(
                    LocalNav provides Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {}),
                ) {
                    DeviceScreenContent(
                        vm = vmState.value,
                        onDeleteRecords = { deletedRecords++ },
                        onRemoved = { onRemovedCount++ },
                    )
                }
            }
        }

        ui.onNodeWithText("删除这台电脑的记录…").performScrollTo().performClick()
        ui.onNodeWithText("删除这台电脑的记录？").assertIsDisplayed()
        ui.onNodeWithText("删除记录").performClick()
        assertEquals(1, deletedRecords)
        ui.onNodeWithText("删除这台电脑的记录？").assertDoesNotExist()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setDeviceAction(
                DeviceManagementActionState.newBuilder()
                    .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_DELETE_MACHINE_RECORDS)
                    .setDeviceId("mac-1")
                    .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_FAILED)
                    .setErrorText(CoreText.newBuilder().setLiteral("delete failed"))
                    .setSeq(2L),
            ).build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("delete failed").performScrollTo().assertIsDisplayed()

        ui.runOnUiThread {
            vmState.value = baseVm.toBuilder().setDeviceAction(
                DeviceManagementActionState.newBuilder()
                    .setKind(DeviceManagementActionKind.DEVICE_MANAGEMENT_ACTION_KIND_DELETE_MACHINE_RECORDS)
                    .setDeviceId("mac-1")
                    .setStatus(DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED)
                    .setSeq(2L),
            ).build()
        }
        ui.waitForIdle()
        assertEquals(1, onRemovedCount)
    }

    @Test
    fun localStateAbandonSuccessionConfirmDialogClosesOnConfirm() {
        val discarded = mutableListOf<Boolean>()
        val vm = AccountSecurityViewModel.newBuilder()
            .setHasPendingOp(true)
            .setPendingOp(
                AccountSecurityPendingOpView.newBuilder()
                    .setDescription(CoreText.newBuilder().setKey("security.the_security_operation_s_outcome_is_unverified_continue_the"))
                    .setContinueLabel(CoreText.newBuilder().setKey("security.verify_and_continue"))
                    .setCanContinue(true)
                    .setShowDiscard(true)
                    .setDiscardEnabled(true)
                    .setDiscardLabel(CoreText.newBuilder().setKey("security.abandon_this_succession_preparation_security"))
                    .setDiscardRequiresConfirm(true)
                    .setDiscardConfirmTitle(CoreText.newBuilder().setKey("security.abandon_this_succession_preparation"))
                    .setDiscardConfirmBody(CoreText.newBuilder().setKey("security.the_public_key_may_already_be_published_abandoning_only"))
                    .setDiscardConfirmOk(CoreText.newBuilder().setKey("new_session.android_abandon")),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                PendingSecurityOperationPage(
                    vm = vm,
                    onDiscard = { discarded += it },
                )
            }
        }
        ui.onNodeWithText("放弃此接任准备").performClick()
        ui.onNodeWithText("放弃").assertExists().performClick()
        assertEquals(listOf(true), discarded)
        ui.onNodeWithText("放弃").assertDoesNotExist()
    }
}
