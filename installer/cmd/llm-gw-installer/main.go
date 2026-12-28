// llm-gw-installer - llm-gateway-go 跨平台一键安装器
//
//	llm-gw-installer doctor      检测环境
//	llm-gw-installer install     安装并部署
//	llm-gw-installer uninstall   卸载
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kaixuan/llm-gateway-go/installer/internal/activation"
	"github.com/kaixuan/llm-gateway-go/installer/internal/dbinit"
	"github.com/kaixuan/llm-gateway-go/installer/internal/dockerutil"
	"github.com/kaixuan/llm-gateway-go/installer/internal/envdetect"
	"github.com/kaixuan/llm-gateway-go/installer/internal/imgsrc"
	"github.com/kaixuan/llm-gateway-go/installer/internal/prompt"
	"github.com/kaixuan/llm-gateway-go/installer/internal/report"
	"github.com/kaixuan/llm-gateway-go/installer/internal/secrets"
)

const installerVersion = "1.0.0"

// ── 内嵌资源（go:embed） ────────────────────────────────────────
// go:embed 路径必须在当前文件同目录或子目录下
// 所以把资源放在 embeddata/ 目录里

//go:embed embeddata/compose.yml
var composeYAML []byte

//go:embed embeddata/install-report.md.tmpl
var reportTemplate []byte

//go:embed embeddata/00-prereqs.sql
var sqlPrereqs []byte

//go:embed embeddata/01-schema.sql
var sqlSchema []byte

//go:embed embeddata/02-seed.sql
var sqlSeed []byte

//go:embed embeddata/startup/392_candidate_failure_logs_monthly_partition.sql
var candidateFailureLogsMonthlyPartitionMigration392 []byte

//go:embed embeddata/startup/535_candidate_failure_logs_atomic_promote.sql
var candidateFailureLogsAtomicPromoteMigration535 []byte

//go:embed embeddata/startup/517_handoff_pending_confirmations.sql
var handoffPendingConfirmationsMigration517 []byte

//go:embed embeddata/startup/527_handoff_durable_goal_state.sql
var handoffDurableGoalStateMigration527 []byte

//go:embed embeddata/startup/534_handoff_logs_hot_columnar.sql
var handoffLogsHotColumnarMigration534 []byte

//go:embed embeddata/startup/612_native_responses_capability.sql
var nativeResponsesCapabilityMigration612 []byte

//go:embed embeddata/startup/617_candidate_failure_logs_hot_contract.sql
var candidateFailureLogsHotContractMigration617 []byte

//go:embed embeddata/startup/803_candidate_failure_logs_hot_column_reconcile.sql
var candidateFailureLogsHotColumnReconcileMigration803 []byte

//go:embed embeddata/startup/805_session_dim_reconcile.sql
var sessionDimReconcileMigration805 []byte

//go:embed embeddata/startup/471_session_summaries_archival.sql
var sessionSummariesArchivalMigration471 []byte

//go:embed embeddata/startup/426_task_type_centroids.sql
var taskTypeCentroidsMigration426 []byte

//go:embed embeddata/startup/470_cache_metrics.sql
var cacheMetricsMigration470 []byte

//go:embed embeddata/startup/472_cache_metrics_partitions.sql
var cacheMetricsPartitionsMigration472 []byte

//go:embed embeddata/startup/456_session_v2_display_columns.sql
var sessionV2DisplayColumnsMigration456 []byte

//go:embed embeddata/startup/467_sessions_title_user_tags.sql
var sessionsTitleUserTagsMigration467 []byte

//go:embed embeddata/startup/351_session_analytics_tables.sql
var sessionAnalyticsTablesMigration351 []byte

//go:embed embeddata/startup/573_drop_request_logs_body_columns.sql
var dropRequestLogsBodyColumnsMigration573 []byte

//go:embed embeddata/startup/577_request_logs_view_customer_id.sql
var requestLogsViewCustomerIdMigration577 []byte

//go:embed embeddata/startup/610_request_class_due_at.sql
var requestClassDueAtMigration610 []byte

//go:embed embeddata/startup/487_request_logs_add_system_fingerprint.sql
var requestLogsAddSystemFingerprintMigration487 []byte

//go:embed embeddata/startup/603_repair_request_logs_schema_consistency.sql
var repairRequestLogsSchemaConsistencyMigration603 []byte

//go:embed embeddata/startup/388_billing_cancellation_audit.sql
var billingCancellationAuditMigration388 []byte

//go:embed embeddata/startup/484_request_logs_hot_add_status_code.sql
var requestLogsHotAddStatusCodeMigration484 []byte

//go:embed embeddata/startup/486_credential_model_bindings_add_probe_revert_at.sql
var credentialModelBindingsProbeRevertAt486 []byte

//go:embed embeddata/startup/491_request_logs_queue_timestamps.sql
var requestLogsQueueTimestampsMigration491 []byte

//go:embed embeddata/startup/510_request_type.sql
var requestTypeMigration510 []byte

//go:embed embeddata/startup/532_request_logs_final_success.sql
var requestLogsFinalSuccessMigration532 []byte

//go:embed embeddata/startup/542_request_logs_token_band.sql
var requestLogsTokenBandMigration542 []byte

//go:embed embeddata/startup/543_request_logs_discard_events.sql
var requestLogsDiscardEventsMigration543 []byte

//go:embed embeddata/startup/485_request_logs_add_raw_model_name.sql
var requestLogsAddRawModelNameMigration485 []byte

//go:embed embeddata/startup/806_session_bodies_partitions_heap.sql
var sessionBodiesPartitionsHeapMigration806 []byte

//go:embed embeddata/startup/640_session_turns_protocol_fields.sql
var sessionTurnsProtocolFieldsMigration640 []byte

//go:embed embeddata/startup/478_auto_route_affinity.sql
var autoRouteAffinityMigration478 []byte

//go:embed embeddata/startup/511_state_transitions_table.sql
var requestJourneyMigration511 []byte

//go:embed embeddata/startup/515_state_transitions_seq_unique.sql
var requestJourneyMigration515 []byte

// R42 (2026-09-18): durable family base tables — 657/722 prerequisites,
// without which installer fresh installs aborted with 42P01 at 657.
//
//go:embed embeddata/startup/516_durable_llm_tasks.sql
var durableLlmTasksMigration516 []byte

//go:embed embeddata/startup/520_durable_task_settlement_intents.sql
var durableTaskSettlementIntentsMigration520 []byte

//go:embed embeddata/startup/521_repair_state_transitions_tenant.sql
var requestJourneyMigration521 []byte

//go:embed embeddata/startup/530_request_journey_contract.sql
var requestJourneyMigration530 []byte

//go:embed embeddata/startup/531_request_journey_tenant_uniqueness.sql
var requestJourneyMigration531 []byte

//go:embed embeddata/startup/536_stats_analytics_foundation.sql
var statsMigration536 []byte

//go:embed embeddata/startup/537_usage_facts.sql
var statsMigration537 []byte

//go:embed embeddata/startup/539_stats_reconciliation_tenant.sql
var statsMigration539 []byte

//go:embed embeddata/startup/540_stats_event_inbox_consumer.sql
var statsMigration540 []byte

// 541 creates candidate_binding_scope_revision, which startup migration 568
// (credential_priority_flag) indexes into. Without it a fresh install aborts
// at 568 with `relation "public.candidate_binding_scope_revision" does not
// exist`, because 541 was never registered in the installer.
//
//go:embed embeddata/startup/541_candidate_binding_scope_revision.sql
var statsMigration541 []byte

//go:embed embeddata/startup/544_stats_adjustments_alignment.sql
var statsMigration544 []byte

//go:embed embeddata/startup/545_stats_reconciliation_phantom_resolution.sql
var statsMigration545 []byte

//go:embed embeddata/startup/546_stats_reconciliation_diffs_unique.sql
var statsMigration546 []byte

//go:embed embeddata/startup/547_session_project_attribution.sql
var statsMigration547 []byte

//go:embed embeddata/startup/548_stats_reconciliation_diffs_identity.sql
var statsMigration548 []byte

//go:embed embeddata/startup/550_session_title_states_expand.sql
var sessionTitleStatesMigration550 []byte

//go:embed embeddata/startup/551_session_title_states_indexes.sql
var sessionTitleStatesMigration551 []byte

//go:embed embeddata/startup/552_request_journey_durable_outbox.sql
var requestJourneyMigration552 []byte

//go:embed embeddata/startup/553_approval_resume_claim.sql
var approvalResumeMigration553 []byte

//go:embed embeddata/startup/554_goal_runs.sql
var goalRunsMigration554 []byte

//go:embed embeddata/startup/555_goal_run_actions_lease_fencing.sql
var goalRunActionsLeaseFencingMigration555 []byte

//go:embed embeddata/startup/560_session_summaries_tenant_uniqueness.sql
var sessionSummariesTenantUniquenessMigration560 []byte

//go:embed embeddata/startup/561_request_logs_view_origin_actor.sql
var requestLogsViewOriginActorMigration561 []byte

//go:embed embeddata/startup/562_fix_request_logs_bodies_partitions_heap.sql
var fixRequestLogsBodiesPartitionsHeapMigration562 []byte

//go:embed embeddata/startup/563_session_summary_trigger_on_hot.sql
var sessionSummaryTriggerOnHotMigration563 []byte

//go:embed embeddata/startup/564_session_summary_backfill_safe.sql
var sessionSummaryBackfillSafeMigration564 []byte

//go:embed embeddata/startup/565_cost_usd_pricing_backfill.sql
var costUsdPricingBackfillMigration565 []byte

//go:embed embeddata/startup/566_credentials_governor_revision.sql
var credentialsGovernorRevisionMigration566 []byte

//go:embed embeddata/startup/567_session_analysis_metadata.sql
var sessionAnalysisMetadataMigration567 []byte

//go:embed embeddata/startup/568_credential_priority_flag.sql
var credentialPriorityFlagMigration568 []byte

//go:embed embeddata/startup/569_candidate_binding_scope_revision_canonical.sql
var candidateBindingScopeRevisionCanonicalMigration569 []byte

//go:embed embeddata/startup/570_model_offers_insert_priority_passthrough.sql
var modelOffersInsertPriorityPassthroughMigration570 []byte

//go:embed embeddata/startup/571_candidate_binding_scope_revision_canonical_priority_hash.sql
var candidateBindingScopeRevisionCanonicalPriorityHashMigration571 []byte

//go:embed embeddata/startup/572_session_summary_large_token_ratio.sql
var sessionSummaryLargeTokenRatioMigration572 []byte

//go:embed embeddata/startup/600_outbound_body_to_bodies_hot.sql
var outboundBodyToBodiesHotMigration600 []byte

//go:embed embeddata/startup/601_request_logs_bodies_drop_metadata.sql
var requestLogsBodiesDropMetadataMigration601 []byte

//go:embed embeddata/startup/602_request_logs_promote_atomic.sql
var requestLogsPromoteAtomicMigration602 []byte

//go:embed embeddata/startup/606_session_summaries_agent_expert_tags.sql
var sessionSummariesAgentExpertTagsMigration606 []byte

//go:embed embeddata/startup/618_request_journey_snapshot_receipts.sql
var journalSnapshotReceiptsMigration618 []byte

//go:embed embeddata/startup/614_session_bodies_hot.sql
var sessionBodiesHotMigration614 []byte

//go:embed embeddata/startup/615_session_bodies_hot_promote_function.sql
var sessionBodiesHotPromoteMigration615 []byte

//go:embed embeddata/startup/620_provider_error_details_tenant_scope.sql
var providerErrorDetailsTenantScopeMigration620 []byte

//go:embed embeddata/startup/621_provider_error_details_cleanup_index.sql
var providerErrorDetailsCleanupIndexMigration621 []byte

//go:embed embeddata/startup/622_provider_error_aggregator_state.sql
var providerErrorAggregatorStateMigration622 []byte

//go:embed embeddata/startup/623_journal_snapshot_receipts_projection_base.sql
var journalSnapshotProjectionBaseMigration623 []byte

//go:embed embeddata/startup/624_candidate_failure_logs_promote_atomic_v2.sql
var candidateFailureLogsPromoteAtomicV2Migration624 []byte

//go:embed embeddata/startup/625_session_bodies_unified_explicit.sql
var sessionBodiesUnifiedExplicitMigration625 []byte

//go:embed embeddata/startup/626_session_bodies_hot_promote_reconcile.sql
var sessionBodiesHotPromoteReconcileMigration626 []byte

//go:embed embeddata/startup/627_candidate_failure_logs_aggregation_id_unified.sql
var candidateFailureLogsAggregationIdUnifiedMigration627 []byte

//go:embed embeddata/startup/628_candidate_failure_logs_promote_atomic_v3.sql
var candidateFailureLogsPromoteAtomicV3Migration628 []byte

//go:embed embeddata/startup/629_audit_attachments_cleanup.sql
var auditAttachmentsCleanupMigration629 []byte

//go:embed embeddata/startup/630_session_aggregate_outbox.sql
var sessionAggregateOutboxMigration630 []byte

//go:embed embeddata/startup/631_provider_credential_soft_delete.sql
var providerCredentialSoftDeleteMigration631 []byte

//go:embed embeddata/startup/635_drop_session_turns_unified.sql
var dropSessionTurnsUnifiedMigration635 []byte

//go:embed embeddata/startup/637_session_bodies_unified_today_visible.sql
var sessionBodiesUnifiedTodayVisibleMigration637 []byte

//go:embed embeddata/startup/638_session_bodies_promote_guard.sql
var sessionBodiesPromoteGuardMigration638 []byte

//go:embed embeddata/startup/639_provider_error_details_credential.sql
var providerErrorDetailsCredentialMigration639 []byte

//go:embed embeddata/startup/644_tuning_views_selfcheck_and_candidate_failure_cache.sql
var tuningViewsSelfcheckCandidateFailureCacheMigration644 []byte

//go:embed embeddata/startup/645_session_bodies_hot_request_unique_repair.sql
var sessionBodiesHotRequestUniqueRepairMigration645 []byte

//go:embed embeddata/startup/646_proxy_management_canonical.sql
var proxyManagementCanonicalMigration646 []byte

//go:embed embeddata/startup/647_goal_client_signal.sql
var goalClientSignalMigration647 []byte

//go:embed embeddata/startup/649_routing_analytics_probe_filter.sql
var routingAnalyticsProbeFilterMigration649 []byte

//go:embed embeddata/startup/650_auto_route_selection_treatment_attribution.sql
var autoRouteSelectionTreatmentAttributionMigration650 []byte

//go:embed embeddata/startup/651_provider_quality_hot_rollup.sql
var providerQualityHotRollupMigration651 []byte

//go:embed embeddata/startup/652_system_monitor_fallback_queue.sql
var systemMonitorFallbackQueueMigration652 []byte

//go:embed embeddata/startup/653_archive_credential_model_index_canonical_return.sql
var archiveCredentialModelIndexCanonicalReturnMigration653 []byte

//go:embed embeddata/startup/654_archive_credential_model_index_detach_drop.sql
var archiveCredentialModelIndexDetachDropMigration654 []byte

//go:embed embeddata/startup/655_session_summaries_schema_reconcile.sql
var sessionSummariesSchemaReconcileMigration655 []byte

//go:embed embeddata/startup/656_auto_route_selections_hot.sql
var autoRouteSelectionsHotMigration656 []byte

//go:embed embeddata/startup/657_durable_llm_tasks_decision_history.sql
var durableTasksDecisionHistoryMigration657 []byte

//go:embed embeddata/startup/658_auto_route_structured_features.sql
var autoRouteStructuredFeaturesMigration658 []byte

//go:embed embeddata/startup/659_legacy_promote_atomic_cte.sql
var legacyPromoteAtomicCTEMigration659 []byte

//go:embed embeddata/startup/660_credential_model_weekly_peak_unique.sql
var credentialModelWeeklyPeakUniqueMigration660 []byte

//go:embed embeddata/startup/662_feature_distribution_stats.sql
var featureDistributionStatsMigration662 []byte

//go:embed embeddata/startup/663_training_export.sql
var trainingExportMigration663 []byte

//go:embed embeddata/startup/664_provider_error_details_agg_key_dedup.sql
var providerErrorDetailsAggKeyDedupMigration664 []byte

//go:embed embeddata/startup/632_audit_attachments_filesystem_cleanup.sql
var auditAttachmentsFilesystemCleanupMigration632 []byte

//go:embed embeddata/startup/666_orchestration_and_stats_tables.sql
var orchestrationAndStatsTablesMigration666 []byte

//go:embed embeddata/startup/667_llm_hourly_stats_timestamp_fix.sql
var llmHourlyStatsTimestampFixMigration667 []byte

//go:embed embeddata/startup/668_llm_hourly_stats_final_fix.sql
var llmHourlyStatsFinalFixMigration668 []byte

//go:embed embeddata/startup/669_training_human_annotations.sql
var trainingHumanAnnotationsMigration669 []byte

//go:embed embeddata/startup/670_routing_optimization.sql
var routingOptimizationMigration670 []byte

//go:embed embeddata/startup/671_local_provider_catalog.sql
var localProviderCatalogMigration671 []byte

//go:embed embeddata/startup/672_local_first_title_summary_routing.sql
var localFirstTitleSummaryRoutingMigration672 []byte

//go:embed embeddata/startup/673_annotation_stats_empty_table_fix.sql
var annotationStatsEmptyTableFixMigration673 []byte

//go:embed embeddata/startup/674_annotation_request_id_unique.sql
var annotationRequestIdUniqueMigration674 []byte

//go:embed embeddata/startup/675_qwen38_family_vendor.sql
var qwen38FamilyVendorMigration675 []byte

//go:embed embeddata/startup/676_routing_opt_active_fix.sql
var routingOptActiveFixMigration676 []byte

//go:embed embeddata/startup/677_session_summaries_canonical_bootstrap.sql
var sessionSummariesCanonicalBootstrapMigration677 []byte

//go:embed embeddata/startup/678_request_logs_bodies_hot_unique_repair_and_model_offers_columns.sql
var requestLogsBodiesHotUniqueRepairMigration678 []byte

//go:embed embeddata/startup/679_local_credential_unique.sql
var localCredentialUniqueMigration679 []byte

//go:embed embeddata/startup/680_request_logs_current_month_view_bootstrap.sql
var requestLogsCurrentMonthViewBootstrapMigration680 []byte

//go:embed embeddata/startup/681_provider_error_details_fingerprint_restore_8part.sql
var providerErrorDetailsFingerprintRestore8partMigration681 []byte

//go:embed embeddata/startup/804_credential_model_context_window_columns.sql
var credentialModelContextWindowColumnsMigration804 []byte

//go:embed embeddata/startup/682_model_offers_context_window_columns.sql
var modelOffersContextWindowColumnsMigration682 []byte

//go:embed embeddata/startup/683_session_dim_ownership_columns.sql
var sessionDimOwnershipColumnsMigration683 []byte

//go:embed embeddata/startup/684_drop_stale_provider_error_tenant_fingerprint.sql
var dropStaleProviderErrorTenantFingerprintMigration684 []byte

//go:embed embeddata/startup/685_task_default_routing_tenant_text.sql
var taskDefaultRoutingTenantTextMigration685 []byte

//go:embed embeddata/startup/686_fix_session_module_executions_2026_10_bounds.sql
var fixSessionModuleExecutions2026_10BoundsMigration686 []byte

//go:embed embeddata/startup/687_fix_473_partition_0800_bounds.sql
var fix473Partition0800BoundsMigration687 []byte

//go:embed embeddata/startup/688_promote_default_retention_align_go_scheduler.sql
var promoteDefaultRetentionAlignGoSchedulerMigration688 []byte

//go:embed embeddata/startup/689_candidate_failure_logs_partitions_heap.sql
var candidateFailureLogsPartitionsHeapMigration689 []byte

//go:embed embeddata/startup/690_session_summaries_archived_ttl_index.sql
var sessionSummariesArchivedTTLIndexMigration690 []byte

//go:embed embeddata/startup/691_proxy_region_policy.sql
var proxyRegionPolicyMigration691 []byte

//go:embed embeddata/startup/692_session_summaries_user_intent_widen.sql
var sessionSummariesUserIntentWidenMigration692 []byte

//go:embed embeddata/startup/693_provider_models_canonical_cleared_at.sql
var providerModelsCanonicalClearedAtMigration693 []byte

//go:embed embeddata/startup/694_partition_ensure_timezone.sql
var partitionEnsureTimezoneMigration694 []byte

//go:embed embeddata/startup/695_request_logs_promote_final_success_self_heal.sql
var requestLogsPromoteFinalSuccessSelfHealMigration695 []byte

//go:embed embeddata/startup/696_request_logs_view_system_fingerprint.sql
var requestLogsViewSystemFingerprintMigration696 []byte

//go:embed embeddata/startup/697_request_logs_promote_system_fingerprint.sql
var requestLogsPromoteSystemFingerprintMigration697 []byte

//go:embed embeddata/startup/698_promote_hot_partition_timezone_pin.sql
var promoteHotPartitionTimezonePinMigration698 []byte

//go:embed embeddata/startup/699_supplier_errors_ensure_timezone_pin.sql
var supplierErrorsEnsureTimezonePinMigration699 []byte

//go:embed embeddata/startup/700_request_logs_view_raw_model_name.sql
var requestLogsViewRawModelNameMigration700 []byte

//go:embed embeddata/startup/701_credential_balance_floor.sql
var credentialBalanceFloorMigration701 []byte

//go:embed embeddata/startup/703_supplier_errors_promote_timezone_pin.sql
var supplierErrorsPromoteTimezonePinMigration703 []byte

//go:embed embeddata/startup/706_session_family_s1a.sql
var sessionFamilyS1aMigration706 []byte

//go:embed embeddata/startup/707_session_turns_s1a.sql
var sessionTurnsS1aMigration707 []byte

//go:embed embeddata/startup/708_session_bodies_s1a.sql
var sessionBodiesS1aMigration708 []byte

//go:embed embeddata/startup/711_hosted_tasks.sql
var hostedTasksMigration711 []byte

//go:embed embeddata/startup/712_session_mirror_outbox.sql
var sessionMirrorOutboxMigration712 []byte

//go:embed embeddata/startup/713_session_turns_cost_precision.sql
var sessionTurnsCostPrecisionMigration713 []byte

// R34 (2026-09-17 audit): five-point sync backfill — 704/705/709/710 had
// drifted out of the installer (R30 leftover #8), and 714/715 landed after
// it. 714 has no Go-side ensure mirror, so the installer was the ONLY
// delivery channel that could apply it on a fresh install and it was
// silently missing there.
//
//go:embed embeddata/startup/704_plan_quota_probe_backoff.sql
var planQuotaProbeBackoffMigration704 []byte

//go:embed embeddata/startup/705_request_logs_reattach_detached_partitions.sql
var requestLogsReattachDetachedPartitionsMigration705 []byte

//go:embed embeddata/startup/709_work_type_route_coverage.sql
var workTypeRouteCoverageMigration709 []byte

//go:embed embeddata/startup/710_request_logs_view_session_family_v2.sql
var requestLogsViewSessionFamilyV2Migration710 []byte

//go:embed embeddata/startup/714_partition_timezone_pin_remaining.sql
var partitionTimezonePinRemainingMigration714 []byte

//go:embed embeddata/startup/715_route_incidents_pending_state.sql
var routeIncidentsPendingStateMigration715 []byte

//go:embed embeddata/startup/716_unify_probe_health_views.sql
var unifyProbeHealthViewsMigration716 []byte

//go:embed embeddata/startup/717_request_logs_hot_column_alignment.sql
var requestLogsHotColumnAlignmentMigration717 []byte

//go:embed embeddata/startup/718_drop_redundant_indexes_and_add_ttl_indexes.sql
var dropRedundantIndexesMigration718 []byte

//go:embed embeddata/startup/719_unify_ensure_shadowed_indexes_and_parent_index_owner.sql
var unifyEnsureShadowedIndexesMigration719 []byte

//go:embed embeddata/startup/720_rls_policy_vocabulary_unification.sql
var rlsPolicyVocabularyUnificationMigration720 []byte

//go:embed embeddata/startup/721_credential_balance_source_and_error.sql
var credentialBalanceSourceAndErrorMigration721 []byte

//go:embed embeddata/startup/722_durable_family_schema_convergence.sql
var durableFamilySchemaConvergenceMigration722 []byte

//go:embed embeddata/startup/723_rls_enable_attachments_and_cfl_old.sql
var rlsEnableAttachmentsAndCflOldMigration723 []byte

//go:embed embeddata/startup/724_task_type_corrections.sql
var taskTypeCorrectionsMigration724 []byte

// R42 (2026-09-18): parallel-session 725 landed with canonical copies only
// (same five-point gap as 720/721); registered here and below.
//
//go:embed embeddata/startup/725_r41_request_logs_and_tmp_super_admin_bypass.sql
var r41RequestLogsSuperAdminBypassMigration725 []byte

// R43 (2026-09-18): 726 (58384b0d8) landed with the embeddata copy only —
// same five-point gap as 720/721/725; registered here and below.
//
//go:embed embeddata/startup/726_restore_credential_model_index_hot_unique.sql
var restoreCredentialModelIndexHotUniqueMigration726 []byte

// R48 (2026-09-20): 730 session role hierarchy — sessions 角色三列 +
// role_task_llm_mapping 二维路由表（role × task_kind → LLM 偏好）+
// 轻量池 tier 修正。五点同步已随本次一并完成。
//
//go:embed embeddata/startup/730_session_role_hierarchy.sql
var sessionRoleHierarchyMigration730 []byte

// R50 (2026-09-21): 731 auto_route_selections 角色路由归因三列
// （agent_role/task_kind/routing_source，父表+hot 双表）——亲和学习
// 剔除 role 强制选型行的数据基础。五点同步随本轮一并完成。
//
//go:embed embeddata/startup/731_auto_route_selection_role_attribution.sql
var autoRouteSelectionRoleAttributionMigration731 []byte

// R50 (2026-09-21): 733/734 会话存储解耦 v3（session_turn_details 特征层 +
// canonical 视图 details JOIN）。本体由 v3 会话线交付（731/732 撞号重编
// 733/734），漏做 installer 五点同步致契约门禁红，本处补齐（事务兼容，
// 走常规 single-transaction 通道）。
//
//go:embed embeddata/startup/session_turns_hot_bootstrap.sql
var sessionTurnsHotBootstrap []byte

// taskprofile 后续轮 (2026-09-21): 733/734 会话存储解耦 v3 五点同步补齐
// ——session v3 落地（035f9382e / 8e86ddcbc）只跑了 db.Open 与 schema 通道，
// 五点同步移交本轮收口（733 特征层表族 + 734 canonical 视图 LEFT JOIN
// 替换 30 个 NULL 占位）。需在 session_turns_hot_bootstrap 之后执行以
// 保证 session_turn_details_hot 拿到 hot 表存在性。
//
//go:embed embeddata/startup/733_session_turn_details.sql
var sessionTurnDetailsMigration733 []byte

//go:embed embeddata/startup/734_request_logs_view_details_join.sql
var requestLogsViewDetailsJoinMigration734 []byte

//go:embed embeddata/startup/735_models_canonical_active_folded_unique.sql
var canonicalFoldedUniqueMigration735 []byte

//go:embed embeddata/startup/736_maas_rate_multiplier.sql
var maasRateMultiplierMigration736 []byte

//go:embed embeddata/startup/737_maas_reconciliation_findings.sql
var maasReconciliationFindingsMigration737 []byte

//go:embed embeddata/startup/738_view_chain_credits_rate_multiplier.sql
var viewChainCreditsRateMultiplierMigration738 []byte

//go:embed embeddata/startup/739_promote_functions_rate_multiplier.sql
var promoteFunctionsRateMultiplierMigration739 []byte

//go:embed embeddata/startup/740_view_chain_client_ip.sql
var viewChainClientIPMigration740 []byte

//go:embed embeddata/startup/742_hosted_task_recalled_event.sql
var hostedTaskRecalledEventMigration742 []byte

//go:embed embeddata/startup/743_normalize_provider_protocol.sql
var normalizeProviderProtocolMigration743 []byte

//go:embed embeddata/startup/745_report_snapshots.sql
var reportSnapshotsMigration745 []byte

//go:embed embeddata/startup/746_report_snapshots_internal_dims.sql
var reportSnapshotsInternalDimsMigration746 []byte

//go:embed embeddata/startup/747_session_mirror_outbox_source_claim.sql
var sessionMirrorOutboxSourceClaimMigration747 []byte

//go:embed embeddata/startup/748_selfcheck_system_key_tier.sql
var selfcheckSystemKeyTierMigration748 []byte

//go:embed embeddata/startup/750_usage_facts_daily_partition.sql
var usageFactsDailyPartitionMigration750 []byte

//go:embed embeddata/startup/751_usage_facts_partition_tz_pin.sql
var usageFactsPartitionTzPinMigration751 []byte

//go:embed embeddata/startup/752_mock_probe_history.sql
var mockProbeHistoryMigration752 []byte

//go:embed embeddata/startup/753_session_turn_logs_ttl.sql
var sessionTurnLogsTTLMigration753 []byte

//go:embed embeddata/startup/754_archive_request_logs_default.sql
var archiveRequestLogsDefaultMigration754 []byte

//go:embed embeddata/startup/756_request_logs_id_index.sql
var requestLogsIDIndexMigration756 []byte

//go:embed embeddata/startup/757_session_turns_origin_actor_projection.sql
var sessionTurnsOriginActorProjectionMigration757 []byte

//go:embed embeddata/startup/758_routeincident_missing_columns.sql
var routeincidentMissingColumnsMigration758 []byte

//go:embed embeddata/startup/759_report_snapshots_grain_dims.sql
var reportSnapshotsGrainDimsMigration759 []byte

//go:embed embeddata/startup/801_session_turn_details_duplicate_drain.sql
var sessionTurnDetailsDuplicateDrainMigration801 []byte

//go:embed embeddata/startup/802_session_turn_details_gw_task_id_index.sql
var sessionTurnDetailsGwTaskIDIndexMigration802 []byte

//go:embed embeddata/startup/760_analysis_events_inbox_ttl_indexes.sql
var analysisEventsInboxTTLIndexesMigration760 []byte

//go:embed embeddata/startup/761_stats_inbox_sync_status_backfill.sql
var statsInboxSyncStatusBackfillMigration761 []byte

//go:embed embeddata/startup/762_session_project_backfill_chain.sql
var sessionProjectBackfillChainMigration762 []byte

//go:embed embeddata/startup/763_provider_events_contract.sql
var providerEventsContractMigration763 []byte

//go:embed embeddata/startup/764_request_logs_tenant_ts_index.sql
var requestLogsTenantTsIndexMigration764 []byte

//go:embed embeddata/startup/765_bodies_columnar_storage.sql
var bodiesColumnarStorageMigration765 []byte

//go:embed embeddata/startup/800_provider_endpoint_protocols.sql
var providerEndpointProtocolsMigration800 []byte

//go:embed embeddata/startup/807_request_logs_bodies_hot_drop_duplicate_request_id_index.sql
var requestLogsBodiesHotDropDuplicateRequestIDIndexMigration807 []byte

// 808/809（2026-10-01 Round 44 收口轮）。新登记一条启动迁移要接三处：
// embeddata 文件、这里的 go:embed 变量、下面 embeddedSQLFiles 映射。
// 少接任何一处，installer 模块的 TestStartupFilesAreAllEmbedded 就是红的，
// 而 fresh-install 路径会静默地漏掉这条迁移 —— 因为 StartupFiles 里已经
// 登记了它，dbinit 却找不到文件。
//
//go:embed embeddata/startup/808_request_logs_default_partition.sql
var requestLogsDefaultPartitionMigration808 []byte

//go:embed embeddata/startup/809_instance_release_status_nullable_release_id.sql
var instanceReleaseStatusNullableReleaseIDMigration809 []byte

//go:embed embeddata/startup/813_supplier_errors_partitions_heap.sql
var supplierErrorsPartitionsHeap813 []byte

//go:embed embeddata/startup/814_adaptive_probe_targets_hot_subquery.sql
var adaptiveProbeTargetsHotSubquery814 []byte

//go:embed embeddata/startup/815_request_logs_view_stage_band_cff.sql
var requestLogsViewStageBandCff815 []byte

//go:embed embeddata/startup/816_request_logs_view_client_ip_projection.sql
var requestLogsViewClientIPProjection816 []byte

// 817 换掉 816 的**字符类** client_ip 守卫为 pg_input_is_valid(v,'inet')。
// 816 的守卫只挡得住非字符集垃圾；192.168.1 / deadbeef / ::: 全部通过它，
// 然后死在 ::inet 上并打挂整条 canonical 视图（审计 §9.64，本机真库复现）。
// 不装它，新装机器会永久停在「已知会崩」的守卫形态上。
//
//go:embed embeddata/startup/817_request_logs_view_client_ip_semantic_guard.sql
var requestLogsViewClientIPSemanticGuard817 []byte

// 818 (2026-10-02, 存储优化 v2): ursm_node_snapshot_min 的 payload 字段拆分。
// 与 813–817 互不依赖（不碰 canonical 视图链、不碰 supplier_errors/adaptive
// probe 族），故排在 8xx 块末尾。
//
//go:embed embeddata/startup/818_ursm_snapshot_typed_columns.sql
var ursmSnapshotTypedColumnsMigration818 []byte

//go:embed embeddata/startup/821_session_turns_abandoned_marker.sql
var sessionTurnsAbandonedMarker820 []byte

//go:embed embeddata/startup/822_session_summaries_health_pending_index.sql
var sessionSummariesHealthPendingIndex822 []byte

//go:embed embeddata/startup/823_session_turns_request_status.sql
var sessionTurnsRequestStatus823 []byte

//go:embed embeddata/startup/824_request_status_rate_limited_projection.sql
var requestStatusRateLimitedProjection824 []byte

//go:embed embeddata/startup/825_modality_graded_verification.sql
var modalityGradedVerification825 []byte

//go:embed embeddata/startup/826_model_baseline_price.sql
var modelBaselinePrice826 []byte

//go:embed embeddata/startup/827_modality_verification_progress_view.sql
var modalityVerificationProgress827 []byte

//go:embed embeddata/startup/828_supplier_errors_unified_tracked.sql
var supplierErrorsUnifiedTracked828 []byte

//go:embed embeddata/startup/831_work_type_route_source.sql
var workTypeRouteSource831 []byte

//go:embed embeddata/startup/832_model_baseline_observation_health.sql
var modelBaselineObservationHealth832 []byte

//go:embed embeddata/startup/833_supplier_price_nonneg_check.sql
var supplierPriceNonnegCheck833 []byte

//go:embed embeddata/startup/837_routing_mv_refresh_state.sql
var routingMVRefreshState837 []byte

//go:embed embeddata/startup/838_analyze_skip_frozen_month.sql
var analyzeSkipFrozenMonth838 []byte

//go:embed embeddata/startup/839_autovac_current_month_heap_handoff.sql
var autovacCurrentMonthHeapHandoff839 []byte

//go:embed embeddata/startup/840_analyze_stats_throttle_slot.sql
var analyzeStatsThrottleSlot840 []byte

//go:embed embeddata/startup/841_monthly_partition_retention.sql
var monthlyPartitionRetention841 []byte

//go:embed embeddata/startup/842_credential_model_index_latest_bucket_idx.sql
var credentialModelIndexLatestBucketIdx842 []byte

//go:embed embeddata/startup/843_candidate_failure_logs_ts_desc_idx.sql
var candidateFailureLogsTsDescIdx843 []byte

//go:embed embeddata/startup/844_supplier_view_cache_baseline_columns.sql
var supplierViewCacheBaselineColumns844 []byte

//go:embed embeddata/startup/845_stats_event_dedup_join_index.sql
var statsEventDedupJoinIndex845 []byte

//go:embed embeddata/startup/846_session_turns_req_status_backfill_idx.sql
var sessionTurnsReqStatusBackfillIdx846 []byte

//go:embed embeddata/startup/847_credential_routing_scope.sql
var credentialRoutingScope847 []byte

//go:embed embeddata/startup/848_billing_unit_and_audio_seconds.sql
var billingUnitAndAudioSeconds848 []byte

//go:embed embeddata/startup/849_session_turns_req_status_backfill_cover_idx.sql
var sessionTurnsReqStatusBackfillCoverIdx849 []byte

//go:embed embeddata/startup/850_session_summaries_project_backfill_recent_idx.sql
var sessionSummariesProjectBackfillRecentIdx850 []byte

//go:embed embeddata/startup/851_disable_overbroad_pii_ip_address_rule.sql
var disableOverbroadPiiIpAddressRule851 []byte

//go:embed embeddata/startup/856_usage_ledger_ts_cover_agg_idx.sql
var usageLedgerTsCoverAggIdx856 []byte

//go:embed embeddata/startup/860_rename_request_logs_family_pending_delete.sql
var renameRequestLogsFamilyPendingDelete860 []byte

//go:embed embeddata/startup/861_candidate_failure_view_absorb_session_id.sql
var candidateFailureViewAbsorbSessionId861 []byte

//go:embed embeddata/startup/862_partition_family_leading_ts_idx.sql
var partitionFamilyLeadingTsIdx862 []byte

//go:embed embeddata/startup/863_handoff_partition_am_aware.sql
var handoffPartitionAmAware863 []byte

//go:embed embeddata/startup/864_model_aliases_bare_raw_name_active_idx.sql
var modelAliasesBareRawNameActiveIdx864 []byte

//go:embed embeddata/startup/865_session_bodies_kind_reconcile.sql
var sessionBodiesKindReconcile865 []byte

//go:embed embeddata/startup/866_sanitize_rule_management.sql
var sanitizeRuleManagement866 []byte

//go:embed embeddata/startup/867_session_summaries_last_request_at_idx.sql
var sessionSummariesLastRequestAtIdx867 []byte

//go:embed embeddata/startup/868_credential_model_stream_mode.sql
var credentialModelStreamMode868 []byte

//go:embed embeddata/startup/869_promote_session_turns_trace_events.sql
var promoteSessionTurnsTraceEvents869 []byte

// 870（2026-10-17 24h 审计轮慢 SQL）：usage_ledger 月度对账覆盖索引。
// 建在父表上以级联到现存与未来分区；实测 10 月分区 313,546 行
// 36,480.768ms → 10,082.199ms（−72%）、缓冲 −81%，转 Index Only Scan。
//
//go:embed embeddata/startup/870_usage_ledger_recon_cover_idx.sql
var usageLedgerReconCover870 []byte

// 871：route_incident_events 的 created_at 首列索引。
// 建它的理由不是「查询慢」而是「无法安全地按时间留存」——原四个索引全把
// created_at 放末位，范围条件只能全索引扫描，实测冷缓存 25.7s vs
// statement_timeout 30s。必须 CONCURRENTLY，且带 dbinit:no-transaction 标记。
//
//go:embed embeddata/startup/871_route_incident_events_created_at_idx.sql
var routeIncidentEventsCreatedAtIdx871 []byte

//go:embed embeddata/startup/872_credential_model_index_partitions_heap.sql
var cmiPartitionsHeap872 []byte

//go:embed embeddata/startup/873_usage_ledger_ts_cover_cache_agg_idx.sql
var usageLedgerCoverCacheAgg873 []byte

//go:embed embeddata/startup/874_session_turns_client_request_id_idx.sql
var sessionTurnsClientRequestIdIdx874 []byte

//go:embed embeddata/startup/875_ursm_snapshot_empty_response_rate_5m.sql
var ursmSnapshotEmptyResponseRate5m875 []byte

//go:embed embeddata/startup/876_drop_prefix_covered_parent_indexes.sql
var dropPrefixCoveredParentIndexes876 []byte

//go:embed embeddata/startup/877_session_turns_search_text_trgm.sql
var sessionTurnsSearchTextTrgm877 []byte

//go:embed embeddata/startup/878_supplier_errors_partition_indexes.sql
var supplierErrorsPartitionIndexes878 []byte

//go:embed embeddata/startup/879_drop_session_summaries_redundant_session_key_uidx.sql
var dropSessionSummariesRedundantSessionKeyUidx879 []byte

//go:embed embeddata/startup/881_drop_attack_vectors_embedding_index.sql
var dropAttackVectorsEmbeddingIndex881 []byte

//go:embed embeddata/startup/880_session_write_timeout_budget.sql
var sessionWriteTimeoutBudget880 []byte

//go:embed embeddata/startup/882_request_logs_cost_negative_partial_idx.sql
var requestLogsCostNegativePartialIdx882 []byte

//go:embed embeddata/startup/883_session_family_cost_view_metrics.sql
var sessionFamilyCostViewMetrics883 []byte

//go:embed embeddata/startup/884_session_family_v_analytics_views.sql
var sessionFamilyVAnalyticsViews884 []byte

//go:embed embeddata/startup/890_drop_request_logs_v1_family.sql
var dropRequestLogsV1Family890 []byte

//go:embed embeddata/startup/891_session_turns_cost_negative_partial_idx.sql
var sessionTurnsCostNegativePartialIdx891 []byte

//go:embed embeddata/startup/892_ursm_snapshot_slot_daily.sql
var ursmSnapshotSlotDaily892 []byte

//go:embed embeddata/startup/885_session_turns_host_tags.sql
var sessionTurnsHostTags885 []byte

//go:embed embeddata/startup/886_session_bodies_storage_comment.sql
var sessionBodiesStorageComment886 []byte

//go:embed embeddata/startup/887_session_turns_search_text_fts.sql
var sessionTurnsSearchTextFTS887 []byte

//go:embed embeddata/startup/888_session_family_join_index_gaps.sql
var sessionFamilyJoinIndexGaps888 []byte

//go:embed embeddata/startup/889_session_turns_tools_population.sql
var sessionTurnsToolsPopulation889 []byte

// ★ 2026-10-21（R60 轮）：以下 5 条**此前从未被登记** ⇒ 全新安装的库缺
// provider_models.source 等 5 个列 ⇒ db.Open 的 ensure 链直接 42703
// ⇒ 「全新安装 = 装完即炸」（已实测复现 db::TestEnsureAsrCatalogSeed_RealDB
// 与 sql-migrations-startup::TestMigration715FreshChainApplyMigrations 两条真库门）。
// 全部是 ADD COLUMN / CREATE TABLE IF NOT EXISTS ⇒ 幂等。
// 逐条理由与依赖顺序见 installer/internal/dbinit/runner.go 的 StartupFiles 注释。
//
//go:embed embeddata/startup/361b_provider_models_source_prelude.sql
var providerModelsSourcePrelude361b []byte

//go:embed embeddata/startup/375_offline_requests_status.sql
var offlineRequestsStatus375 []byte

//go:embed embeddata/startup/376_offline_activation_code.sql
var offlineActivationCode376 []byte

//go:embed embeddata/startup/387_session_analysis_inference.sql
var sessionAnalysisInference387 []byte

//go:embed embeddata/startup/427_task_type_centroids_model.sql
var taskTypeCentroidsModel427 []byte

//go:embed embeddata/startup/893_fresh_install_partition_prereq.sql
var freshInstallPartitionPrereq893 []byte

//go:embed embeddata/startup/894_rebind_candidate_failure_logs_diagnosis_view.sql
var rebindCandidateFailureLogsDiagnosisView894 []byte

//go:embed embeddata/startup/895_domain_chain_startup_images.sql
var domainChainStartupImages895 []byte

//go:embed embeddata/startup/896_offline_activation_requests_columns_reassert.sql
var offlineActivationRequestsColumnsReassert896 []byte

// 897（2026-10-23，会话族 final_success 自愈轮）：给 session_turns 族的 hot 排水
// 补上 final_success 自愈步（与 695 给 v1 request_logs 族加的 demote 步逐字同款）。
// ★ 那个族后来被 890 退役 ⇒ ⇒ 自愈没随族迁走 ⇒ ⇒ 真正有同款病灶的会话族一直
// 缺这一步 ⇒ ⇒ 批次撞 uq_session_turns_final_success ⇒ 23505 整批回滚 ⇒
// hot 表无限涨 + 父表停止接收冷行。
// ★ 函数体 = 869（生产现行体）整段 + 一处 demote 插入 ⇒ ⇒ 零语义变更。
//
//go:embed embeddata/startup/897_session_turns_promote_final_success_self_heal.sql
var sessionTurnsPromoteFinalSuccessSelfHeal897 []byte

// 898（2026-10-23，会话族 hot 排水轮）：补上 public.session_bodies_hot 的
// **ts 首列索引**。
// ★ 该 hot 表的 6 个索引中没有一个以 ts 为首列 ⇒ 批次选取走 Seq Scan + Sort
//
//	（实测 cost 1602~1623）；★ 对照组 session_turns_hot 有
//	idx_session_turns_hot_ts (ts, id, partition_date) ⇒ Index Only Scan。
//
// ★ ★ 交付缺口（带精确失败点）：614 @ 6973a9fb8（= 生产 schema_migrations
//
//	记账时刻那一版）把该索引定义成带 `WHERE ts > now() - interval '8 hours'`
//	谓词的 partial index ⇒ now() 非 IMMUTABLE ⇒ PG 拒绝 ⇒ **从未建成**，
//	且其后同文件的 idx_session_bodies_hot_partition_date 也从未执行；而其
//	前面的 _lookup / _request 建成了 ⇒ 与生产现状逐条吻合。⇒ 修好了的
//	614（368202126）因**台账已记 applied**而永远到不了生产，⇒ 且 614
//	不在通道 files=() ⇒ 通道也不补 ⇒ **双通道都到不了**。
//
// ★ 形态照抄仓内样板 idx_session_turns_hot_ts ⇒ (ts, id, partition_date)。
// ★ 用 CONCURRENTLY：hot 表是活写表，普通 CREATE INDEX 会阻断写入。
// ⚠ 诚实边界：实测批次选取只花 30ms（Sort 未溢写）⇒ 本索引**不**是 60s
//
//	超时的解（60s 在写侧，实测 ≈79ms/行）⇒ 它消除的是「批次选取随表体量
//	线性劣化」这个放大器。
//
//go:embed embeddata/startup/898_session_bodies_hot_ts_index.sql
var sessionBodiesHotTsIndex898 []byte

// 899（2026-10-23，会话族 hot 排水轮）：把
// promote_session_bodies_hot_to_partition 的**生产现行体**下沉成迁移
// （★ session_bodies 族的 copy-gap 修复）。
// ★ 活库上装的是**裸 ON CONFLICT DO NOTHING** + reconciled CTE 的形态
//
//	（实测 src_len=3486）⇒ 逐字等于 db/db.go 的
//	ensureSessionBodiesPromoteDrain（每次网关启动都重装）⇒ ⇒ **这个形态
//	只活在 Go 源码里，不在任何迁移里**。
//
// ★ 而仓内四版迁移（615/626/638/708）全是带仲裁目标的
//
//	`ON CONFLICT (id, partition_date)` ⇒ ⇒ 「只跑迁移不启 Go」会把它装回
//	生产 ⇒ ⇒ 23505 复发 + 毒丸行卡死 hot 窗口 ⇒ ⇒ 修法在通道路径上无效。
//
// ★ 函数体逐字等于生产现行体 ⇒ 语义零变更。
//
//go:embed embeddata/startup/899_session_bodies_promote_body_sink.sql
var sessionBodiesPromoteBodySink899 []byte

// 900（2026-10-23，llmgo 生产页面修复轮）：把 FreeDiscovery 数据模型
// （084 + 087 的列）**再投递**给升级通道库与新装链。
// ★ 交付缺口：升级通道（deploy-lib/db-changelog.sh）只把 version ≥ 412 视为
//
//	pending ⇒ 084（<412）从未到达任何生产库；db-changelog 084 行自证
//	「applied+verified (本地 llm-gateway 库, psql 手动应用)」⇒ 只在本地
//	开发库手动应用过。⇒ 生产共享库实测无 provider_templates /
//	discovery_tasks / discovery_results ⇒ R39 的
//	ProviderTemplatesProvisioned()=false ⇒ /api/free-discovery/* 一律 503
//	"database disabled"（245 journal 逐字佐证）。
//
// ★ 形态：逐字复用 084 的幂等 DDL + 并入 087 的三个健康反馈列
//
//	（ADD COLUMN IF NOT EXISTS）；新装链此前同样缺这三张表（084 不在任何
//	通道）⇒ 本迁移同时补齐新装路径；升级库全 no-op。
//
//go:embed embeddata/startup/900_freediscovery_schema_reassert.sql
var freediscoverySchemaReassert900 []byte

// 901（2026-10-23，llmgo 生产页面修复轮）：给分区父表 public.usage_ledger
// 补 (api_key_id, ts DESC) WHERE api_key_id IS NOT NULL 部分索引。
// ★ usage_ledger_2026_09（742 MB）/ _2026_10（345 MB）的既有四组索引首列
//
//	全是 request_id / tenant_id / ts，没有 api_key_id ⇒ /api/usage/{id}
//	三端点的 `WHERE api_key_id=$1 AND ts 范围` 只能走 ts 首列索引 +
//	api_key_id Filter ⇒ EXPLAIN ANALYZE 实测「7 天窗口 0 行的 key 73」
//	耗 6,983 ms（每 worker 移除 64,822 行）⇒ keys 详情页使用统计在负载
//	窗口整体超时（"query failed"）。
//
// ★ 形态照抄 hot 侧既有样板 usage_ledger_hot_api_key_id_ts_idx（逐列一致）；
//
//	普通 CREATE INDEX（父表不支持 CONCURRENTLY）+ lock_timeout=60s /
//	statement_timeout=10min（891 同款）。
//
//go:embed embeddata/startup/901_usage_ledger_api_key_id_ts_idx.sql
var usageLedgerApiKeyIdTsIdx901 []byte

// 902（2026-10-24，R146 存储效率轮 §143.102 / P5 落地）：stats_event_dedup
// 索引合并 —— pkey 换体 UNIQUE(event_id) INCLUDE(occurred_at)，
// 删除严格冗余的 (event_id, occurred_at) 复合索引（845 所建）。
// ★ 冗余的机制证明：pkey(event_id) 保证全表 event_id 唯一 ⇒ 复合键第二列
//
//	从来没有「同 event_id 第二行」可排序；151 MB 那条相对 pkey 的唯一增值是
//	covering（把 occurred_at 装进索引元组）⇒ INCLUDE 体 pkey 完整承接。
//
// ★ 三处消费方逐个过（本地一次性库实测，脚本
//
//	scripts/local/143102_p5_dedup_pkey_include_local_experiment.sql）：
//	ON CONFLICT (event_id) 仍工作、四处双列等值 JOIN 仍 Index Only、
//	唯一性不变式仍强制。
//
// ★ 252 实测（2026-10-24 只读）：旧索引合计 pkey 114 MB + 复合 151 MB =
//
//	265 MB ⇒ 合并后单条 INCLUDE 体 ≈ 旧复合体量（~151 MB，两值都进索引
//	元组）⇒ 净省 ≈ 旧 pkey 的 114 MB（表 409 MB → ~295 MB）。
//
// ★ 幂等：换体段按目录态判定（pkey 已带 INCLUDE ⇒ 跳过）；兜底 DROP
//
//	保证重跑不留孤儿 tmp（实验阶段 4 抓出无守卫重跑留 20 MB 孤儿后补）。
//
//go:embed embeddata/startup/902_stats_event_dedup_pkey_include.sql
var statsEventDedupPkeyInclude902 []byte

//go:embed embeddata/startup/902_stats_event_dedup_pkey_include.down.sql
var statsEventDedupPkeyInclude902Down []byte

// 903（2026-10-24，R84 慢端点归因轮）：public.sessions 补
// (updated_at DESC, session_id DESC) 索引。
// ★ 根因：会话列表的排序键 (updated_at DESC, session_id DESC) **没有任何
//
//	索引能提供该序** ⇒ 规划器只能 Seq Scan + top-N Sort ⇒ Sort 必须把
//	439,106 行全部物化才能吐出第一行 ⇒ Limit 无法提前停 ⇒ 整条 JOIN 链跑满。
//
// ★ 实测（252 EXPLAIN ANALYZE，生产只读）：生产查询原样 32,089.911 ms；
//
//	只加本索引（事务内建索引后 ROLLBACK，生产零持久变更）⇒ 3.639 ms，
//	shared hit 9,876,509 → 640。
//
// ★ 口径零变化：本迁移**不改任何查询**；同一 REPEATABLE READ 快照内
//
//	两个结果集 22 行（含表头）逐字一致。
//
// ★ 普通 CREATE INDEX（分区父表不支持 CONCURRENTLY）+ lock_timeout=60s
//
//	/ statement_timeout=10min（891/901 同款）。public.sessions 是热写表
//	（session_aggregator.go:216 每请求一次 upsert）⇒ 构建期持 SHARE 锁
//	阻塞该分区写 ⇒ 该迁移应落在低峰窗口。
//
//go:embed embeddata/startup/903_sessions_updated_at_session_id_index.sql
var sessionsUpdatedAtSessionIdIndex903 []byte

//go:embed embeddata/startup/903_sessions_updated_at_session_id_index.down.sql
var sessionsUpdatedAtSessionIdIndex903Down []byte

// 904（2026-10-27，R89 inspector-stats 慢端点归因轮）：给
// public.session_dim / public.session_summaries 补两条**部分索引**。
// ★ 病灶（252 生产只读实测，2026-10-27）：GET
//
//	/api/admin/sessions/inspector-stats 的 L2/L3 两条聚合腿**都没有时间窗**
//	⇒ 都是全表聚合：L3 `status='closed' AND closed_at >= CURRENT_DATE`
//	要全扫 90 万行 session_dim 再丢掉 100%（Rows Removed by Filter: 301,024）；
//	L2 `AVG(health_score) WHERE health_score IS NOT NULL` 要全扫 86 万行
//	session_summaries 再丢掉 55 万行（Rows Removed by Filter: 184,361）。
//	★ 根因：session_dim 的 7 条既有索引没有一条含 closed_at；
//	session_summaries 的 19 条里只有 health_score IS **NULL** 侧的
//	idx_session_summaries_health_pending ⇒ NOT NULL 侧无索引可承接。
//
// ★ 修复效果（事务内建索引 + EXPLAIN ANALYZE + ROLLBACK，生产零持久变更）：
//
//	L2 389.373 ms → 119.706 ms（Parallel Seq Scan → Parallel Index Only Scan）
//	L3 195.432 ms →   0.100 ms（Parallel Seq Scan → Index Only Scan）
//	索引体积 8,192 B + 2,120 kB。
//
// ★ 口径零变化：本迁移**不改任何查询**，只加索引 ⇒ 结果集取值不变。
// ★ 两张表都**不是分区表**（relkind='r'）⇒ 可用普通 CREATE INDEX；
//
//	仍不用 CONCURRENTLY（startup 迁移默认在事务里跑）。
//	两张都是热写表 ⇒ 构建期持 SHARE 锁阻塞该表写入 ⇒ 落在低峰窗口。
//
//go:embed embeddata/startup/904_inspector_stats_partial_indexes.sql
var inspectorStatsPartialIndexes904 []byte

//go:embed embeddata/startup/904_inspector_stats_partial_indexes.down.sql
var inspectorStatsPartialIndexes904Down []byte

// 905（2026-10-24，R92 稀有过滤 500@30s 轮）：给 public.session_turns
// （分区父表）与 public.session_turns_hot 补两条 **model 维度复合索引**。
// ★ 病灶（252 生产只读实测，2026-10-24）：GET /api/admin/turns/sessions
//
//	带 `?model=` 时**恒 500@30s**（角色级 statement_timeout=30s）。
//	★ build 2841（R90 的两腿 EXISTS 已上线）直连 REPEAT=3 实测：
//	  ?limit=20                       200 200 200   0.878 0.155 0.111 s
//	  ?limit=20&api_key_id=105        200 200 200   9.576 0.216 0.151 s
//	  ?limit=20&model=deepseek-ai%2F…  500 500 500  30.008 30.007 30.018 s
//	  ?limit=20&provider=14           200 200 200   0.358 0.100 0.080 s
//	  ?limit=20&status_code=500       200 200 200   0.554 0.181 0.153 s
//	⇒ ★★ R90「四条全修」的结论被证伪：只有 model 那条仍 500。
//
// ★ 真因不是「形状」而是**稀有过滤值 ⇒ 外层会话深扫**：该 model 命中
//
//	458 轮 / **30 个会话**，而 public.sessions 有 441,112 个会话；
//	列表是 `ORDER BY s.updated_at DESC LIMIT 21` ⇒ 必须扫到凑够 21 行
//	⇒ EXPLAIN 实测外层 Rows Removed by Filter: 72,455 + 277,899 = 350,354。
//
// ★ 修复效果（事务内建索引 + EXPLAIN ANALYZE + ROLLBACK，生产零持久变更）：
//
//	model（稀有） 30,008 ms → **8.0 ms**；provider='14' 358 ms → **48.6 ms**。
//
// ★ 只给 model 建索引：provider n_distinct=20、status_code n_distinct=8
//
//	⇒ **没有选择性** ⇒ 给它们建索引会让规划器更倾向「轮次驱动 + 大哈希构建」
//	⇒ 实测退化到 **10,080 ms**。
//
// ★ 分区父表不支持 CREATE INDEX CONCURRENTLY ⇒ 用普通 CREATE INDEX；
//
//	仍不用 CONCURRENTLY（startup 迁移默认在事务里跑）。
//	实测构建时长 18,512 ms（父表）+ 28 ms（hot）⇒ ★ 这 ~18.5 秒里
//	session_turns 的写入被 SHARE 锁阻塞 ⇒ 落在低峰窗口。
//
//go:embed embeddata/startup/905_turns_session_model_index.sql
var turnsSessionModelIndex905 []byte

//go:embed embeddata/startup/905_turns_session_model_index.down.sql
var turnsSessionModelIndex905Down []byte

//go:embed embeddata/startup/906_turns_api_key_numeric_partial_index.sql
var turnsApiKeyNumericPartialIndex906 []byte

//go:embed embeddata/startup/906_turns_api_key_numeric_partial_index.down.sql
var turnsApiKeyNumericPartialIndex906Down []byte

// ★ R96：routing_analytics_source 换成「会话族两腿 + LATERAL 回定位」
//   ⇒ 消除刷新链里 45 万行 session_turn_details 顺序扫
//   （252 实测中位 4,482.8 ms → 2,270.8 ms；口径逐行等价 EXCEPT ALL 0/0）。
//   ★ 零 DDL：只做 CREATE OR REPLACE VIEW（实测 245 ms，保留 OID ⇒ matview 依赖不动）。

//go:embed embeddata/startup/907_routing_analytics_source_lateral.sql
var routingAnalyticsSourceLateral907 []byte

//go:embed embeddata/startup/907_routing_analytics_source_lateral.down.sql
var routingAnalyticsSourceLateral907Down []byte

// ★ R166：routing_analytics_source 父表腿从 LATERAL 逐行回定位换成
//   「普通 LEFT JOIN + partition_date 日界下推」⇒ details 侧执行期分区裁剪
//   + Hash Join 可选，消掉 ~2.75 万次/刷新 的逐行探针
//   （252 实测整计划 buffers 147K → 52K，-64%；探针单次成本随宿主负载漂 100x+）。
//   ★ 零 DDL：只做 CREATE OR REPLACE VIEW（保留 OID ⇒ matview 依赖不动）。

//go:embed embeddata/startup/910_routing_analytics_source_hashjoin.sql
var routingAnalyticsSourceHashJoin910 []byte

//go:embed embeddata/startup/910_routing_analytics_source_hashjoin.down.sql
var routingAnalyticsSourceHashJoin910Down []byte

// 908（2026-10-24，R147 存储效率续轮）：删除 route_incident_events 的
// 零消费方索引 idx_route_incident_events_type_created (event_type,
// created_at DESC)。★ 判决链：全仓 Go 代码无任何 event_type 谓词查询本表；
// 历史上唯一使用者（30 天留存 DELETE）已被 871 的 created_at 首列索引取代；
// 不背书任何约束；写路径每次 INSERT 白维护它（同表 uq_idem 5.2 天 42 万次
// 扫描的热表）。★ 配套 db/db.go ensure 同批删除同名 CREATE（防复活）；
// baseline 刻意保留（718 先例：fresh-install 链建出→908 删掉）。
// 252 实测 110 MB / idx_scan=1（5.2 天窗口）。
//
//go:embed embeddata/startup/908_route_incident_events_type_created_drop.sql
var routeIncidentEventTypeCreatedDrop908 []byte

//go:embed embeddata/startup/908_route_incident_events_type_created_drop.down.sql
var routeIncidentEventTypeCreatedDrop908Down []byte

//go:embed embeddata/startup/909_session_summaries_search_trgm_indexes.sql
var sessionSummariesSearchTrgmIndexes909 []byte

//go:embed embeddata/startup/909_session_summaries_search_trgm_indexes.down.sql
var sessionSummariesSearchTrgmIndexes909Down []byte

//go:embed embeddata/startup/911_local_audio_catalog.sql
var localAudioCatalog911 []byte

//go:embed embeddata/startup/912_session_recording_trash.sql
var sessionRecordingTrash912 []byte

//go:embed embeddata/startup/912_session_recording_trash.down.sql
var sessionRecordingTrash912Down []byte

//go:embed embeddata/startup/913_maas_monthly_bills_coupons.sql
var maasMonthlyBillsCoupons913 []byte

//go:embed embeddata/startup/913_maas_monthly_bills_coupons.down.sql
var maasMonthlyBillsCoupons913Down []byte

//go:embed embeddata/startup/914_session_turns_origin_stage_check.sql
var sessionTurnsOriginStageCheck914 []byte

//go:embed embeddata/startup/914_session_turns_origin_stage_check.down.sql
var sessionTurnsOriginStageCheck914Down []byte

// ★ 916（R178 轮）：会话族 api_key_id **归一表达式**的 (CASE, ts DESC) 索引。
// ★ 含 CREATE INDEX CONCURRENTLY ⇒ 文件首行带 dbinit:no-transaction 标记 ⇒ applySQL 不加 --single-transaction。
//
//go:embed embeddata/startup/916_session_turns_api_key_ts_index.sql
var sessionTurnsAPIKeyTSIndex916 []byte

//go:embed embeddata/startup/916_session_turns_api_key_ts_index.down.sql
var sessionTurnsAPIKeyTSIndex916Down []byte

// ★ 917（拦截持久化轮，2026-10-29）：输出策略拦截审核记录 / 放行表 / 硬阻断
// 清单管理面状态的持久化表。全部幂等（CREATE TABLE/INDEX IF NOT EXISTS）。
//
//go:embed embeddata/startup/917_sanitize_block_reviews.sql
var sanitizeBlockReviews917 []byte

//go:embed embeddata/startup/917_sanitize_block_reviews.down.sql
var sanitizeBlockReviews917Down []byte

// ★ 919（R176 轮；让号记录：初拟 917，被上方拦截持久化轮占用 ⇒ 重取 919/920）：
//
//	ursm_snapshot_slot_daily 补 active_minutes 列，填充函数升级为同步产出它；
//	巡检 base_active 基线由此也能走汇总表。无 CONCURRENTLY ⇒ 默认 --single-transaction 通道。
//
//go:embed embeddata/startup/919_ursm_slot_daily_active_minutes.sql
var ursmSlotDailyActiveMinutes919 []byte

//go:embed embeddata/startup/919_ursm_slot_daily_active_minutes.down.sql
var ursmSlotDailyActiveMinutes919Down []byte

// ★ 920（R176 轮）：node_probe_runs 的 (credential_id, completed_at) 覆盖索引，
//
//	承接 INV-4「双模型探测成功门」的 24h 关联子查询（252 实测 549 次/天 慢+取消）。
//	★ 含 CREATE INDEX CONCURRENTLY ⇒ 文件首行带 dbinit:no-transaction 标记 ⇒ applySQL 不加 --single-transaction。
//
//go:embed embeddata/startup/920_node_probe_runs_cred_completed_idx.sql
var nodeProbeRunsCredCompletedIdx920 []byte

//go:embed embeddata/startup/920_node_probe_runs_cred_completed_idx.down.sql
var nodeProbeRunsCredCompletedIdx920Down []byte

// ★ 924（2026-10-30 R184 轮）：credential_probe_queue 的
//
//	(probe_command, tenant_id, credential_id, raw_model, created_at) 复合索引，
//	承接 integrity_probe_planner「未决完整性事件 → 入队去重」反连接
//	（252 实测 132 次/1,370s 恒定在榜、单次 15,455 buffers 全量过队、产出 0 行）。
//	★ 含 CREATE INDEX CONCURRENTLY ⇒ 文件首行带 dbinit:no-transaction 标记 ⇒ applySQL 不加 --single-transaction。
//
//go:embed embeddata/startup/924_credential_probe_queue_command_key_idx.sql
var credentialProbeQueueCommandKeyIdx924 []byte

//go:embed embeddata/startup/924_credential_probe_queue_command_key_idx.down.sql
var credentialProbeQueueCommandKeyIdx924Down []byte

// ★ 926（2026-10-30 输出合规审计轮）：拦截审核单区分「降级放行」与「硬阻断」。
//   - sanitize_block_reviews 末尾追加 degraded BOOLEAN NOT NULL DEFAULT false
//     （★ 末尾追加 ⇒ 既有列序不变 ⇒ blockReviewColumns 的 scan 对应关系不破）；
//   - 回填 builtin.guard.% 存量行（守卫合成哨兵 ⇒ 降级放行，不是硬阻断）。
//     ★ 幂等：ADD COLUMN IF NOT EXISTS + NOT degraded 守卫 ⇒ 重复执行不写重行。
//     ★ 本条是「五点同步」的第 2 点（go:embed 变量 + embeddedSQLFiles 映射）——
//     ★★ 2026-10-31 12h 审计轮 P0-1：926 此前只做了 embeddata 副本 + StartupFiles
//     ★★ + 通道腿，**漏了本点** ⇒ setupSQLDir() 物化不出该文件 ⇒
//     ★★ dbinit.Runner.applySQL 在 926 处「file not found」⇒ **全新安装/升级在 926 中断**
//     ★★ ⇒ degraded 列不存在 ⇒ 新代码的 INSERT ... degraded / WHERE NOT degraded
//     ★★ 全部 42703（列不存在）⇒ 硬阻断留痕丢失 + insights 503 + 待审徽标静默变 0。
//     ★★ 与 AGENTS.md 记载的 #851（851：只做 installer 漏 main.go）**同型复发**。
//
//go:embed embeddata/startup/926_sanitize_block_review_degraded.sql
var sanitizeBlockReviewDegraded926 []byte

//go:embed embeddata/startup/926_sanitize_block_review_degraded.down.sql
var sanitizeBlockReviewDegraded926Down []byte

// ★ 927（2026-10-31 12h 审计轮）：routing_policy 单例化。
//   - 去重：每个 tenant_id 只留一行（内容不一致 ⇒ 报错不猜）；
//   - 加 UNIQUE (tenant_id) 约束 ⇒ ★ 02-seed.sql 的 ON CONFLICT DO NOTHING
//     **第一次真正生效** ⇒ 后续安装不再堆重复行（★ 根因闭环，
//     ★ 而不是消费侧那两条 SELECT DISTINCT 的自保）。
//     ★ 含 DELETE 回填 + ADD CONSTRAINT ⇒ 自带 lock_timeout / statement_timeout。
//
//go:embed embeddata/startup/927_routing_policy_singleton_unique.sql
var routingPolicySingletonUnique927 []byte

//go:embed embeddata/startup/927_routing_policy_singleton_unique.down.sql
var routingPolicySingletonUnique927Down []byte

// ★ 928（2026-11-02 探测物理隔离方案）：探测流水热表 + 探测分钟聚合表。
//
//	写路径由 LLM_GATEWAY_PROBE_LANE_PHYSICAL 门控；本迁移只建表。
//
//go:embed embeddata/startup/928_probe_traffic_physical_lane.sql
var probeTrafficPhysicalLane928 []byte

//go:embed embeddata/startup/928_probe_traffic_physical_lane.down.sql
var probeTrafficPhysicalLane928Down []byte

// ★ 929（2026-11-02 12h 审计轮 P1）：self_check_runs.error_type 的 CHECK
//
//	闭集补齐 —— 与 errorsx.ErrorKind 闭集对齐。
//	★ 缺口本体：上游 9 提交给 errorsx 加了 6 个新 kind
//	  （request_rejected / circuit_open / fp_slot_saturated /
//	   first_byte_timeout / reply_loop / account_restricted），
//	  而 CHECK 的字面量清单没跟着长 ⇒ 写侧 bg/credential_selfcheck.go:844
//	  写的正是 kind 名 ⇒ finalizeRun 的 UPDATE 被 23514 拒绝 ⇒
//	  **整条 UPDATE 回滚** ⇒ self_check run 行停在 status='running' 的半写态。
//	★ 本迁移只重建该 CHECK，不改任何数据。
//
//go:embed embeddata/startup/929_self_check_error_type_kind_closure.sql
var selfCheckErrorTypeKindClosure929 []byte

//go:embed embeddata/startup/929_self_check_error_type_kind_closure.down.sql
var selfCheckErrorTypeKindClosure929Down []byte

// ★ 930（2026-11-03 同步轮）：self_check_runs.error_type 的 CHECK 闭集再补
//
//	一个 kind —— `model_unavailable`。
//	★ 缺口本体：errorsx 加 `KindModelUnavailable` 的那一笔（`4fe043dc3`，
//	  2026-11-02 12:23）比 929 的落地（07:47）晚 5 小时 ⇒ CHECK 闭集少 1 项。
//	★ 写侧写的就是 kind 名 ⇒ finalizeRun 的 UPDATE 被 23514 拒绝 ⇒ 整条回滚
//	  ⇒ self_check run 行停在 status='running' 的半写态。
//	★ 本迁移只重建该 CHECK，不改任何数据。
//
//go:embed embeddata/startup/930_self_check_error_type_kind_closure_model_unavailable.sql
var selfCheckErrorTypeKindClosureModelUnavailable930 []byte

//go:embed embeddata/startup/930_self_check_error_type_kind_closure_model_unavailable.down.sql
var selfCheckErrorTypeKindClosureModelUnavailable930Down []byte

//go:embed embeddata/startup/931_userscript_capture_family.sql
var userscriptCaptureFamily931 []byte

//go:embed embeddata/startup/931_userscript_capture_family.down.sql
var userscriptCaptureFamily931Down []byte

//go:embed embeddata/startup/932_outbox_events_fresh_install.sql
var outboxEventsFreshInstall932 []byte

//go:embed embeddata/startup/932_outbox_events_fresh_install.down.sql
var outboxEventsFreshInstall932Down []byte

//go:embed embeddata/startup/933_task_events.sql
var taskEvents933 []byte

//go:embed embeddata/startup/933_task_events.down.sql
var taskEvents933Down []byte

// ★ 934–941（2026-11-04 运营管理与价格计费体系 P0/P1 数据地基）：
//
//	商业骨架补列 + credit_ledger 三列两表同改 + 活动/预算/租户价/市场情报族。
//
//go:embed embeddata/startup/934_subscription_plan_commerce_columns.sql
var subscriptionPlanCommerceColumns934 []byte

//go:embed embeddata/startup/934_subscription_plan_commerce_columns.down.sql
var subscriptionPlanCommerceColumns934Down []byte

//go:embed embeddata/startup/935_credit_ledger_owner_campaign_detail.sql
var creditLedgerOwnerCampaignDetail935 []byte

//go:embed embeddata/startup/935_credit_ledger_owner_campaign_detail.down.sql
var creditLedgerOwnerCampaignDetail935Down []byte

//go:embed embeddata/startup/936_subscription_plan_entitlements.sql
var subscriptionPlanEntitlements936 []byte

//go:embed embeddata/startup/936_subscription_plan_entitlements.down.sql
var subscriptionPlanEntitlements936Down []byte

//go:embed embeddata/startup/937_promotion_campaigns.sql
var promotionCampaigns937 []byte

//go:embed embeddata/startup/937_promotion_campaigns.down.sql
var promotionCampaigns937Down []byte

//go:embed embeddata/startup/938_tenant_budgets.sql
var tenantBudgets938 []byte

//go:embed embeddata/startup/938_tenant_budgets.down.sql
var tenantBudgets938Down []byte

//go:embed embeddata/startup/939_tenant_model_rates.sql
var tenantModelRates939 []byte

//go:embed embeddata/startup/939_tenant_model_rates.down.sql
var tenantModelRates939Down []byte

//go:embed embeddata/startup/940_market_price_reference_family.sql
var marketPriceReferenceFamily940 []byte

//go:embed embeddata/startup/940_market_price_reference_family.down.sql
var marketPriceReferenceFamily940Down []byte

//go:embed embeddata/startup/941_supplier_view_market_columns.sql
var supplierViewMarketColumns941 []byte

//go:embed embeddata/startup/941_supplier_view_market_columns.down.sql
var supplierViewMarketColumns941Down []byte

// ★ 942–951（2026-11-05 报价系统 MVP W1 ＋ 2026-11-07 探测时间点规划轮＋R189 252 SQL 审计轮）。
//   embeddata 副本自 W1 轮就位，但 go:embed 变量与 embeddedSQLFiles 映射
//   漏接线（TestStartupFilesAreAllEmbedded 抓住：文件在 setupSQLDir 里缺席）
//   ⇒ 950 增量审计轮与 R189 轮（并行）各自成批补齐后合并。

//go:embed embeddata/startup/942_sales_supply_annotations.sql
var salesSupplyAnnotations942 []byte

//go:embed embeddata/startup/942_sales_supply_annotations.down.sql
var salesSupplyAnnotations942Down []byte

//go:embed embeddata/startup/943_sales_demand_cards.sql
var salesDemandCards943 []byte

//go:embed embeddata/startup/943_sales_demand_cards.down.sql
var salesDemandCards943Down []byte

//go:embed embeddata/startup/944_sales_quotes.sql
var salesQuotes944 []byte

//go:embed embeddata/startup/944_sales_quotes.down.sql
var salesQuotes944Down []byte

//go:embed embeddata/startup/945_sales_quote_versions.sql
var salesQuoteVersions945 []byte

//go:embed embeddata/startup/945_sales_quote_versions.down.sql
var salesQuoteVersions945Down []byte

//go:embed embeddata/startup/946_sales_quote_items.sql
var salesQuoteItems946 []byte

//go:embed embeddata/startup/946_sales_quote_items.down.sql
var salesQuoteItems946Down []byte

//go:embed embeddata/startup/947_sales_quote_approvals.sql
var salesQuoteApprovals947 []byte

//go:embed embeddata/startup/947_sales_quote_approvals.down.sql
var salesQuoteApprovals947Down []byte

//go:embed embeddata/startup/948_sales_quote_shares.sql
var salesQuoteShares948 []byte

//go:embed embeddata/startup/948_sales_quote_shares.down.sql
var salesQuoteShares948Down []byte

//go:embed embeddata/startup/949_supplier_view_binding_id.sql
var supplierViewBindingId949 []byte

//go:embed embeddata/startup/949_supplier_view_binding_id.down.sql
var supplierViewBindingId949Down []byte

//go:embed embeddata/startup/950_probe_queue_source_credential_recovery.sql
var probeQueueSourceCredentialRecovery950 []byte

//go:embed embeddata/startup/950_probe_queue_source_credential_recovery.down.sql
var probeQueueSourceCredentialRecovery950Down []byte

//go:embed embeddata/startup/951_armor_judgments_created_at_idx.sql
var armorJudgmentsCreatedAtIdx951 []byte

//go:embed embeddata/startup/951_armor_judgments_created_at_idx.down.sql
var armorJudgmentsCreatedAtIdx951Down []byte

//go:embed embeddata/startup/952_model_price_versions.sql
var modelPriceVersions952 []byte

//go:embed embeddata/startup/952_model_price_versions.down.sql
var modelPriceVersions952Down []byte

// ★ 958（2026-11-11 总体设计定稿轮 G1，六面补登记 2026-11-12 A-17 收口轮）：
//
//	市场平台注册表 —— 双币制（A-17）区域/币种裁定唯一权威 + A-5 我方平台排除清单。
//	958 当日 applied(245/252) 但漏了 installer 四面登记（embeddata×2 / go:embed /
//	dbinit / apply script）⇒ installer 链部署的机器拿不到 registry 表 ⇒ 本轮补齐。
//
//go:embed embeddata/startup/958_market_platform_registry.sql
var marketPlatformRegistry958 []byte

//go:embed embeddata/startup/958_market_platform_registry.down.sql
var marketPlatformRegistry958Down []byte

// ★ 959（2026-11-12 A-17 双币收口轮）：market_price_reference 双地板 17 列 +
//
//	supplier_market_position 双读数 5 列 + registry 对拍补种 12 平台（958 种子
//	取自 provider_catalog，与同步源 salesdecorate.platform 对拍缺 12）+
//	v_supplier_price_vs_baseline v3 追加双地板投影（29→40 列，append-only）。
//
//go:embed embeddata/startup/959_market_dual_floor_a17.sql
var marketDualFloorA17959 []byte

//go:embed embeddata/startup/959_market_dual_floor_a17.down.sql
var marketDualFloorA17959Down []byte

// ★ 961（2026-11-12 A-17 收口 M2-T4 轮）：market_scoring_runs 每日评分运行
//
//	台账 —— price_confidence_degraded 告警（C3 非 trusted 环比）的两日读数源；
//	写入方 bg.MarketScoringWorker（定稿 M2-T3 评分 job，单事务同写）。
//
//go:embed embeddata/startup/961_market_scoring_runs.sql
var marketScoringRuns961 []byte

//go:embed embeddata/startup/961_market_scoring_runs.down.sql
var marketScoringRuns961Down []byte

// ★ 962（2026-11-12 第五轮）：recent_success_rate / recent_cache_hit_rate
//
//	谓词与既有索引同形（凭据监控摘要 500 根修）。本轮补齐 962 缺失的
//	installer go:embed 双副本 + embeddedSQLFiles map 两行（TestStartupFilesAreAllEmbedded
//	抓 runner.go StartupFiles 已登记而 embed 面 0 —— 六面登记的镜像缺口）。
//
//go:embed embeddata/startup/962_recent_success_rate_index_aligned.sql
var recentSuccessRateIndexAligned962 []byte

//go:embed embeddata/startup/962_recent_success_rate_index_aligned.down.sql
var recentSuccessRateIndexAligned962Down []byte

// ★ 963（2026-11-13 24h 审计轮路径③）：credential_total_requests_rollup ——
//
//	monitor-summary total_requests 预物化表（写入方 bg.CredentialRollupRefresher；
//	读面 O(1) 化、空表回落旧两臂实时计数）。六通道登记：本 embed 双副本 +
//	embeddedSQLFiles map 两行 + runner.go StartupFiles + apply-db-revision-sequence.sh
//	+ db-changelog + schema_migrations 自登记行。
//
//go:embed embeddata/startup/963_credential_total_requests_rollup.sql
var credentialTotalRequestsRollup963 []byte

//go:embed embeddata/startup/963_credential_total_requests_rollup.down.sql
var credentialTotalRequestsRollup963Down []byte

// ★ 963（2026-11-13 全面审计v3 53 增量移交轮）：promote_session_turns_hot_to_partition
//
//	签名默认保留期 '7 days' → '8 hours'（688 的对齐被 640 投递序事故覆盖、
//	869 把在役错值有意保守保留；函数体 = 897 逐字，仅改 DEFAULT 一行）。
//	F-43 收口最后一步。
//
//go:embed embeddata/startup/964_promote_session_turns_default_retention_realign.sql
var promoteSessionTurnsDefaultRetentionRealign963 []byte

//go:embed embeddata/startup/964_promote_session_turns_default_retention_realign.down.sql
var promoteSessionTurnsDefaultRetentionRealign963Down []byte

// ★ 965（2026-11-15 三点审计轮）：api_key_concurrency_minute——per-key
//
//	并发分钟观测表（写入方 bg.KeyConcurrencyStatsWriter；空窗口零写）。
//
//go:embed embeddata/startup/965_api_key_concurrency_minute.sql
var apiKeyConcurrencyMinute965 []byte

//go:embed embeddata/startup/965_api_key_concurrency_minute.down.sql
var apiKeyConcurrencyMinute965Down []byte

// ★ 966（2026-11-15 12h 修订审计轮 P1 收口）：auth_id_mapping 身份映射表
//
//	收编 startup 正典通道（原顶层 migrations/036_ 撞号死文件）。
//
//	★ 2026-11-16 12h 审计轮补正：本文件此前**只登记未投递**——runner.go
//	  StartupFiles 与 installed_startup_migrations.tsv 都已登记，但
//	  embeddata 副本缺失 ⇒ 全新安装/升级在 966 中断（installer's
//	  applySQL 读不到文件）⇒ 三条安装器守卫在 HEAD 直接红。
//	  本次补齐 embeddata 副本 + //go:embed + embeddedSQLFiles 映射。
//
//go:embed embeddata/startup/966_auth_id_mapping_canonical_channel.sql
var authIDMappingCanonicalChannel966 []byte

//go:embed embeddata/startup/966_auth_id_mapping_canonical_channel.down.sql
var authIDMappingCanonicalChannel966Down []byte

// ★ 967（2026-11-16 12h 修订审计轮 P1 根修）：prompt_injection_policies 补
//
//	三列（LLM 判官的成本/失败模式控制列）。
//
//	★ 967 与 966 同型病：投影加了列、迁移没跟上 ⇒ getPolicy 报 42703 ⇒
//	  Detect 报错 ⇒ hook 降级 allow ⇒ 整个注入检测域静默全放行。
//
//go:embed embeddata/startup/967_prompt_injection_llm_policy_columns.sql
var promptInjectionLLMPolicyColumns967 []byte

//go:embed embeddata/startup/967_prompt_injection_llm_policy_columns.down.sql
var promptInjectionLLMPolicyColumns967Down []byte

// ★ 968（2026-11-16 12h 审计轮 0820）：plugin_config 表——插件 provider 选择
//
//	（Native / Casdoor）的持久化。
//	★ 该表的 DDL 原先落在**顶层 migrations/** 目录（死文件区，无执行器接线）
//	  ⇒ 全新安装/211 升级序列**永不建表** ⇒ admin 面上的 provider 选择无法
//	  持久化（loadConfigFromDatabase 读不到表 ⇒ 静默回落 default）。
//	★ 本笔收编进 startup 正典通道 ⇒ 与 967 同样的五点同步纪律齐备。
//
//go:embed embeddata/startup/968_plugin_config.sql
var pluginConfig968 []byte

//go:embed embeddata/startup/968_plugin_config.down.sql
var pluginConfig968Down []byte

// ★ 969（2026-11-16 12h 审计轮 0820）：approval_casdoor_mapping 表——请求ID
//
//	↔ Casdoor 任务ID 的本地映射（双层审批 L2 的持久化面）。
//	★ 该表的 DDL 原先落在 **db/migrations/**（README 明令冻结禁新增）
//	  ⇒ 同样永不建表 ⇒ internal/approval.PgxApprovalStore 首个 INSERT
//	  即 42P01 ⇒ **Casdoor 审批链路在存储层不可用**（P1）。
//
//go:embed embeddata/startup/969_approval_casdoor_mapping.sql
var approvalCasdoorMapping969 []byte

//go:embed embeddata/startup/969_approval_casdoor_mapping.down.sql
var approvalCasdoorMapping969Down []byte

// ★ 970（2026-11-17 定价参考完善）：market_price_platform_quotes——
//
//	salesdecorate 按平台现价明细的网关侧只读副本（运营跨平台比价）。
//
//go:embed embeddata/startup/970_market_price_platform_quotes.sql
var marketPricePlatformQuotes970 []byte

//go:embed embeddata/startup/970_market_price_platform_quotes.down.sql
var marketPricePlatformQuotes970Down []byte

// ★ 971（2026-11-17 同步并行车 + 部署验证轮）：pi_error_analysis_system——
//
//	PI 智能体错误自动分析系统 Phase 1 基础设施：error_analysis_queue
//	（PI 检测错误队列）+ error_analysis_results（LLM 分析结果）+ 统计视图
//	+ updated_at 触发器 + 保留期清理函数。
//
//	★ 本件原以 641_pi_error_analysis_system.sql 落在 sql/migrations/domain/
//	  —— **死文件区**（95 个文件无一件登记进任何执行器）⇒ 它逃过了本仓两道
//	  投递门（sqlguard 三通道覆盖门只扫 startup/；embed 强制门只管 ≥849）。
//	  ⇒ 收编进正典通道并改号 971（≥849 ⇒ embed 门接管；= maxNum ⇒ 三通道
//	  覆盖门的近邻窗口接管）⇒ 今后漏登记/漏 embed 会在 CI 里变红。
//
//go:embed embeddata/startup/971_pi_error_analysis_system.sql
var piErrorAnalysisSystem971 []byte

//go:embed embeddata/startup/971_pi_error_analysis_system.down.sql
var piErrorAnalysisSystem971Down []byte

// ★ 972（2026-11-17 F3 残留地平线根修轮）：model_offers_update_trigger 补
//
//	unavailable_recover_at —— 修「经 model_offers 视图的恢复写入只清
//	reason/unavailable_at、把恢复标记留下」这个根因。
//
//	★ 该视图是 INSTEAD OF UPDATE 触发器，触发器的 SET 清单是手写的一串列名；
//	  211 实测（pg_get_functiondef）清单里有 available / unavailable_reason /
//	  unavailable_at，**唯独没有 unavailable_recover_at** ⇒ 经视图「置可用」的行
//	  落进矛盾态 available=TRUE ∧ recover_at≠NULL ⇒ 节点状态恢复地平线（F3 残留）
//	  在 37~231 行之间反复反弹（2026-11-17 观测 19 轮，从未归零）。
//	★ 仓内早已自述此事（credentialhealth/checker.go:469-473），但只绕了它没修它。
//
//go:embed embeddata/startup/972_model_offers_trigger_recover_at.sql
var modelOffersTriggerRecoverAt972 []byte

//go:embed embeddata/startup/972_model_offers_trigger_recover_at.down.sql
var modelOffersTriggerRecoverAt972Down []byte

// ★ 2026-11-17 审计轮修正（并行列车漏登记）：974 / 975 / 976 三个迁移
//
//	它们的 embeddata 副本与 runner.go 的 StartupFiles 条目**都在**，
//	但 `go:embed` 变量与 embeddedSQLFiles map 条目**都不在**
//	⇒ installer 的 setupSQLDir（把 SQL 从 map 物化到临时目录）
//	   **拿不到这三个文件**
//	⇒ `go test ./installer/cmd/llm-gw-installer/` 直接红
//	   （stats_migrations_test.go：「StartupFiles entry … is not provided by setupSQLDir」）
//	⇒ 部署通道会**静默少跑三个迁移**（974 加列 / 975 建审计表 / 976 加列）
//	   ⇒ 定价对比那条线的 schema 变更根本不会落地。
//
//go:embed embeddata/startup/974_market_price_identity_and_tier.sql
var marketPriceIdentityAndTier974 []byte

//go:embed embeddata/startup/974_market_price_identity_and_tier.down.sql
var marketPriceIdentityAndTier974Down []byte

//go:embed embeddata/startup/975_pricing_suggestion_audit.sql
var pricingSuggestionAudit975 []byte

//go:embed embeddata/startup/975_pricing_suggestion_audit.down.sql
var pricingSuggestionAudit975Down []byte

//go:embed embeddata/startup/976_market_price_platform_quote_region.sql
var marketPricePlatformQuoteRegion976 []byte

//go:embed embeddata/startup/976_market_price_platform_quote_region.down.sql
var marketPricePlatformQuoteRegion976Down []byte

// ★ 977（2026-11-17 PI 错误分析语义订正轮）：pi_error_analysis_semantics——
//
//	订正 971 留下的四语义缺陷：cleanup_old_error_analysis 改时间口径（去掉
//	RETURNING * INTO 标量 与「依赖没人写的标志位」）、v_error_analysis_stats
//	改先按队列聚合（去掉 JOIN 膨胀）、error_analysis_results(queue_id) 加
//	唯一索引（先去重）、L2 检测规则 pattern 的分组/词界修正。
//	★ 零建表 / 零列变更 / 零路由变更 ⇒ 与并行的 Go 侧改动零冲突面。
//
//go:embed embeddata/startup/977_pi_error_analysis_semantics.sql
var piErrorAnalysisSemantics977 []byte

//go:embed embeddata/startup/977_pi_error_analysis_semantics.down.sql
var piErrorAnalysisSemantics977Down []byte

// ★ 978（2026-11-17 PI 规则集交付轮）：pi_canonical_rule_set——
//
//	把 PI 检测的 L1/L2 规则集纳入**可投递通道**：315 / 364 两条种子迁移
//	既不在安装器链（StartupFiles / tsv）也不在存量升级通道的投递面
//	（都 < 对账地板 412 且不在 low-version-delivery.list）⇒ 全新安装的
//	`prompt_injection_rules` **恒空**（表由 01-schema 基线建出 ⇒ 检测器的
//	ensureRulesTable 永不触发）、存量库则缺 privilege_escalation /
//	command_injection ⇒ 977 的 F4 订正在它们身上是 no-op。
//	本件幂等补种 canonical 规则集（364 的 21 条 + 2 条 basic + 977 订正后的
//	两条），令各环境收敛到同一份。
//	★ 零建表 / 零列变更 / 零路由变更 ⇒ 与并行的 Go 侧改动零冲突面。
//
//go:embed embeddata/startup/978_pi_canonical_rule_set.sql
var piCanonicalRuleSet978 []byte

//go:embed embeddata/startup/978_pi_canonical_rule_set.down.sql
var piCanonicalRuleSet978Down []byte

// ★ 979（2026-11-18 PI 分析管理面优化轮）：pi_analysis_applied_actions
//
//	—— error_analysis_results 加 applied_actions JSONB（应用修复的动作
//	明细 + 每条规则旧值快照，供审计与 revert）。971 的 auto_applied /
//	applied_at / applied_by 三列此前零写入方；本件为「一键应用修复」
//	补审计留痕面。幂等（ADD COLUMN IF NOT EXISTS）。
//
//go:embed embeddata/startup/979_pi_analysis_applied_actions.sql
var piAnalysisAppliedActions979 []byte

//go:embed embeddata/startup/979_pi_analysis_applied_actions.down.sql
var piAnalysisAppliedActions979Down []byte

// ★ 980（2026-11-19 PI 统计一致性批判审计轮）：pi_analysis_stats_view_alignment
//
//	—— v_error_analysis_stats 对齐 GetStats 新口径（补 processing/failed/
//	skipped 计数）。视图零运行时消费者，但是 DB 公开真值——不对齐则未来
//	任何读视图的监控/人工查询都会拿到与页面统计卡不同的口径。
//
//go:embed embeddata/startup/980_pi_analysis_stats_view_alignment.sql
var piAnalysisStatsViewAlignment980 []byte

//go:embed embeddata/startup/980_pi_analysis_stats_view_alignment.down.sql
var piAnalysisStatsViewAlignment980Down []byte

// ★ 981（2026-11-19 会话分析系统基础设施）：为 sessions 表添加元数据列，创建物化视图。
//
//	为会话分析系统创建基础设施：
//	- sessions 表新增 project/task/task_category/is_probe 四列
//	- 创建 4 个物化视图：user_session_aggregates, project_task_aggregates,
//	  agent_usage_aggregates, model_usage_aggregates
//	- 创建刷新函数：refresh_session_analytics_view(), refresh_all_session_analytics_views()
//	- 自动标记探测会话并首次数据填充
//
//go:embed embeddata/startup/981_session_analytics_foundation.sql
var sessionAnalyticsFoundation981 []byte

//go:embed embeddata/startup/981_session_analytics_foundation.down.sql
var sessionAnalyticsFoundation981Down []byte

// ★ 925（2026-11-23 981 断链修复轮，★ 排在 981 之前）：
//
//	给 session_summaries 补 total_credits_charged 列。
//	★ 为什么需要它：981 的视图/查询读该列 ⇒ 而该列的**首次创建者**是 990
//	  ⇒ ★ 全新安装按序执行时 981 先于 990 ⇒ 列不存在 ⇒ 42P03（列不存在）
//	  ⇒ 981 断链。★ 存量库能装上是**遗留 schema 早就有该列**的巧合。
//	★ 与 990 逐字同形 ⇒ 990 之后重放是 no-op。
//
// ★ 918/925/973/986（2026-11-23 团队功能底座轮，★ 原编号 055-058 ⇒ 曾用 982-985
// ⇒ 与上游 982_provider_call_attempts（aac6602ab，已 push）撞号 ⇒ 按 919 让号轮
// 先例「未 push 方避让」改占真空号）：
//
//	teams / user_teams / api_keys.team_id / team_budgets 四件套。
//	★ 重编号原因（三条通道都没登记原件 ⇒ 永远不会被应用）见
//	installer/internal/dbinit/runner.go 的 StartupFiles 注释。
var teamsTable918 []byte

var teamsTable918Down []byte
var userTeams925 []byte
var userTeams925Down []byte
var apiKeysTeamId973 []byte
var apiKeysTeamId973Down []byte
var teamBudgets986 []byte
var teamBudgets986Down []byte

// ★ 990/991（2026-11-19 stats 统计口径轮）：统计一致性修复 + 时区标准化。
//
//	★ 2026-11-19 文档一致性轮补五点同步——并行车首提交只写了正典，
//	embeddata/runner/序列清单/tsv 四处全缺（embed 同步门已红）。
//
//go:embed embeddata/startup/990_stats_consistency_fixes.sql
var statsConsistencyFixes990 []byte

//go:embed embeddata/startup/991_stats_timezone_standardization.sql
var statsTimezoneStandardization991 []byte

// ★ 992（2026-11-19 CST 业务时区函数轮）：add_cst_timezone_functions——
//
//	cst_* 函数族（Asia/Shanghai UTC+8），与 991 的 utc_* 族并存。
//	★ 2026-11-19 补五点同步——首提交只写了正典/runner/序列清单，
//	embeddata/map/tsv/db-changelog 四处缺（embed 同步门红）。
//
//go:embed embeddata/startup/992_add_cst_timezone_functions.sql
var cstTimezoneFunctions992 []byte

// ★ 993（2026-11-20 看板对账口径对齐轮 / F4 落实；2026-11-21 审计轮补齐接线）：
// report_snapshots_exact_cost_cents——estimated_cost_cents bigint → numeric(24,6)。
// embeddata 文件自窗口起就在（runner/tsv/docker 通道五面齐），但 go:embed/var/map
// 三面缺失 ⇒ 离线安装包拿不到 993（新装环境 estimated_cost_cents 保持 bigint，
// 与 4e6e14667 起按 numeric(24,6) 工作的写面/读面错位）。
//
//go:embed embeddata/startup/993_report_snapshots_exact_cost_cents.sql
var reportSnapshotsExactCostCents993 []byte

//go:embed embeddata/startup/993_report_snapshots_exact_cost_cents.down.sql
var reportSnapshotsExactCostCents993Down []byte

// ★ 994（2026-11-20 会话分析闭环审计轮）：session_analytics_owner_key_and_close_path——
//
//	981 会话级三视图 owner 键统一 COALESCE 双源 + end_user_count 列；
//	四视图 DROP+CREATE 重建（自愈 252「台账记 applied、视图缺失」）；
//	session_dim 补 stop_reason 列（关闭路径 42703 根修）。
//	文件自带 statement_timeout=30min 守卫（视图级 SELECT 在 252 实测
//	90s~197s，30s 服务端默认会掐断——981 半途而废的机制）。
//
//go:embed embeddata/startup/994_session_analytics_owner_key_and_close_path.sql
var sessionAnalyticsOwnerKey994 []byte

//go:embed embeddata/startup/994_session_analytics_owner_key_and_close_path.down.sql
var sessionAnalyticsOwnerKey994Down []byte

// ★ 995（2026-11-20 错误处理手册轮）：error_playbook ——「错误类型 → 预定执行
//
//	方案」的结构化手册两表（entries + executions）与 5 条种子条目。
//	已知错误走标准模式（预定方案），未知错误由 PI 智能体 log+上下文分析后
//	落一条新条目供后续标准执行。幂等（IF NOT EXISTS + ON CONFLICT DO NOTHING）。
//
//go:embed embeddata/startup/995_error_playbook.sql
var errorPlaybook995 []byte

//go:embed embeddata/startup/995_error_playbook.down.sql
var errorPlaybook995Down []byte

// ★ 996（2026-11-21 青岛联通方案 W1-Q1）：tenant_budgets enforcement_mode ——
//
//	租户月度预算硬拦截开关。warn（默认）=仅告警不拦截（存量行为零变化）；
//	hard=当月花费（credits×cents_per_credit，与 maas_monthly_bills 同源）
//	达 monthly_budget_cents ⇒ 网关 429 tenant_budget_exceeded
//	（default 租户与内部 key 豁免）。幂等加列 + 闭集 CHECK DO 块。
//
//go:embed embeddata/startup/996_tenant_budget_enforcement_mode.sql
var tenantBudgetEnforcementMode996 []byte

//go:embed embeddata/startup/996_tenant_budget_enforcement_mode.down.sql
var tenantBudgetEnforcementMode996Down []byte

//go:embed embeddata/startup/997_tasks_dimension_table.sql
var tasksDimensionTable997 []byte

//go:embed embeddata/startup/997_tasks_dimension_table.down.sql
var tasksDimensionTable997Down []byte

//go:embed embeddata/startup/998_session_summaries_task_association.sql
var sessionSummariesTaskAssociation998 []byte

//go:embed embeddata/startup/998_session_summaries_task_association.down.sql
var sessionSummariesTaskAssociation998Down []byte

//go:embed embeddata/startup/999_session_summary_layers.sql
var sessionSummaryLayers999 []byte

//go:embed embeddata/startup/999_session_summary_layers.down.sql
var sessionSummaryLayers999Down []byte

// ★ 999a（2026-11-24 数据维护手册轮；★ 编号取字母后缀空号：sqlguard migrationNumPrefix 钉死 ^[0-9]{3}_ ⇒ 四位数对守卫隐形；983b/983c 先例）：运维/数据维护手册条目六条 ——
//
//	数据面异常（模型归因缺失/计费口径缺口/会话维度缺失/迁移双账本分叉/
//	跨面视图列序漂移/归档残片）的标准处置路径。全部 prompt 型 +
//	auto_execute=FALSE（fail-closed 同 995）。幂等（纯 INSERT +
//	ON CONFLICT DO NOTHING，零 DDL）⇒ 内容指纹重放零冲突。
//
//go:embed embeddata/startup/973_request_metrics_projection.sql
var requestMetricsProjection973 []byte

//go:embed embeddata/startup/973_request_metrics_projection.down.sql
var requestMetricsProjection973Down []byte

//go:embed embeddata/startup/999a_data_maintenance_playbook.sql
var dataMaintenancePlaybook999a []byte

//go:embed embeddata/startup/999a_data_maintenance_playbook.down.sql
var dataMaintenancePlaybook999aDown []byte

// ★ 999b/999c/999d（2026-11-26 存量缺口收口轮 · 第 31 轮）：★ 三条都是
// 「让生产 SQL 已经引用的列真的有投递来源」—— 来源是第 30 轮新立的
// 「生产 SQL 引用的表与列必须有投递来源创建」门第一次校准时抓出的存量缺口。
//
//	999b：system_probe_runs.total_tokens（探针运行的 token 计量）
//	999c：tool_usage_stats / tool_usage_stats_hot 的 134 形状 13 列
//	      ＋ tool_id、tenant_id 去 NOT NULL ＋ (tool_name, date) 唯一约束
//	999d：licenses / releases 的 tenant_id ＋ 两个查询索引
//
//go:embed embeddata/startup/999b_system_probe_run_tokens.sql
var systemProbeRunTokens999b []byte

//go:embed embeddata/startup/999b_system_probe_run_tokens.down.sql
var systemProbeRunTokens999bDown []byte

//go:embed embeddata/startup/999c_tool_usage_stats_columns.sql
var toolUsageStatsColumns999c []byte

//go:embed embeddata/startup/999c_tool_usage_stats_columns.down.sql
var toolUsageStatsColumns999cDown []byte

//go:embed embeddata/startup/999d_tenant_ops_scope.sql
var tenantOpsScope999d []byte

//go:embed embeddata/startup/999d_tenant_ops_scope.down.sql
var tenantOpsScope999dDown []byte

// ★ 999e（2026-12-01 W4.3 渠道商门户投递收口轮）：resellers 表
//
//	—— admin/reseller_handler.go 的 CRUD 读端/写端引用它，而 999e 那份件
//	只躺在 sql/migrations/startup/ ⇒ 不在任何投递通道 ⇒ 升级库与新装库
//	**都建不出这张表** ⇒ 每个渠道商接口 42P01 / 42703。
//	★ 五点同步的第 ② 点（embeddata 副本 up+down 两件）＋ 第 ③ 点
//	（go:embed 变量 ＋ 下面 embeddedSQLFiles 的两条 map 条目）。
//
//go:embed embeddata/startup/999e_resellers_table.sql
var resellersTable999e []byte

//go:embed embeddata/startup/999e_resellers_table.down.sql
var resellersTable999eDown []byte

// ★ 633（2026-11-27 一周审计轮投递收口的安装器五点补全）：tenant_attachment_quotas。
//
//	★ 幂等 DDL（CREATE TABLE/INDEX IF NOT EXISTS）⇒ 重放无害；633 从未在任何
//	★ 环境应用过（schema_migrations 无 '633' 行）⇒ 零已应用字节变更。
//
//go:embed embeddata/startup/633_tenant_attachment_quotas.sql
var tenantAttachmentQuotas633 []byte

//go:embed embeddata/startup/633_tenant_attachment_quotas.down.sql
var tenantAttachmentQuotas633Down []byte

// ★ 1012（2026-12-03 L309 轮改号 · 组织层级支持预留件）：organizations.parent_org_id。
//
//	★ 原 1005_org_hierarchy_support.sql 与上游 1005_user_roles_array 撞号 ⇒
//	顺延 1012（沿 1c787817a 先例）；零环境应用过 ⇒ 改号零重放风险。
//	预留设计件（文件头自述⏳待业务确认）；ADD COLUMN IF NOT EXISTS 幂等；
//	自带 BEGIN/COMMIT ＋ SET LOCAL 锁守卫。无 down 件（沿 canonical 现状）。
//
//go:embed embeddata/startup/1012_org_hierarchy_support.sql
var orgHierarchySupport1012 []byte

// ★ 1011（2026-12-02 Casdoor 组织映射轮 · L309 轮补安装器腿）：casdoor_org_mapping。
//
//	★ 1c787817a 改号笔只登记了 tsv 清单与 apply 通道 ⇒ 安装器腿（embeddata 副本
//	＋ go:embed 变量 ＋ map 条目 ＋ runner.go StartupFiles）四点全缺 ⇒ 新装库
//	建不出 casdoor_org_mapping ⇒ OrgMapper 查询 42P01。幂等 DDL ＋ 自带
//	BEGIN/COMMIT ＋ 5s lock_timeout / 10min statement_timeout 守卫 ⇒ 重放无害。
//
//go:embed embeddata/startup/1011_casdoor_org_mapping.sql
var casdoorOrgMapping1011 []byte

//go:embed embeddata/startup/1011_casdoor_org_mapping.down.sql
var casdoorOrgMapping1011Down []byte

// ★ 1013（2026-12-03 会话标题生成投递轮引入 · 本轮代上游补安装器腿）：
//
//	上游 ed9285b639 只同步了 embeddata 副本，go:embed 变量与 map 条目缺失 ⇒
//	setupSQLDir 物化不出 1013 ⇒ 新装库缺 sessions 标题列（TestStartupFilesAreAllEmbedded 红）。
//	不碰 canonical SQL 字节（零已应用字节变更）。
//
//go:embed embeddata/startup/1013_session_title_fields.sql
var sessionTitleFields1013 []byte

//go:embed embeddata/startup/1013_session_title_fields.down.sql
var sessionTitleFields1013Down []byte

// ★ 1014（2026-12-03 Casdoor 参数可配置化轮）：plugin_config.casdoor_config JSONB。
//
//	管理面可持久化 Casdoor 连接参数（client_secret 为 AES-256-GCM 密文信封）。
//	幂等 ALTER TABLE ADD COLUMN IF NOT EXISTS ＋ 自带 BEGIN/COMMIT ＋ SET LOCAL
//	锁守卫 ＋ 自登记 schema_migrations。有配套 down 件。
//
//go:embed embeddata/startup/1014_plugin_config_casdoor_params.sql
var pluginConfigCasdoorParams1014 []byte

//go:embed embeddata/startup/1014_plugin_config_casdoor_params.down.sql
var pluginConfigCasdoorParams1014Down []byte

// ★ 1015（2026-12-15 L432 轮 · 366 投递缺口族出路 A）：subscription_plans 的
//
//	**admin 写模型** 14 列 ＋ billing_configs 的 3 列。
//	★ ★★ 关键：**对在役表做 ALTER**（★ 而不是搬运冻结通道的 366 ★★）
//	★ ★★ ⇒ 正典通道已存在同名同表（007 ＋ 934）⇒ ★★ 裸 CREATE TABLE 建不出来
//	★ ★★ ⇒ 搬运会**制造假绿**（★ 门转绿、★ 运行时仍 42703 ★★）。
//	★ 幂等：★ 全部 ADD COLUMN IF NOT EXISTS ＋ 索引 IF NOT EXISTS ＋ 种子
//	★   ON CONFLICT DO NOTHING ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放安全。
//	有配套 down 件。
//
//go:embed embeddata/startup/1015_subscription_plans_commerce_columns.sql
var subscriptionPlansCommerceColumns1015 []byte

//go:embed embeddata/startup/1015_subscription_plans_commerce_columns.down.sql
var subscriptionPlansCommerceColumns1015Down []byte

// ★ 1016（2026-12-21 L445 批判式审计轮 · G4 半开兜底 F1 根因）：
//
//	视图 v_routable_credential_models 的 unavailable_reason CASE 顺序修正 ——
//	周期配额耗尽（quota_state='periodic_exhausted'）必须先于 'suspended' 判定，
//	否则对外报 'availability_suspended' ⇒ 半开词表里的 'quota_periodic_exhausted'
//	分支永远命中不到（211 真库实测该原因词计数为 0）。
//	★ 只改视图口径、不改 is_routable 判据 ⇒ 周期配额凭据仍不可路由。
//	★ 幂等：CREATE OR REPLACE VIEW（重放无害）；自带 BEGIN/COMMIT；无 down 件。
//
//go:embed embeddata/startup/1016_v_routable_credential_models_quota_reason_priority.sql
var routableCredentialModelsQuotaReason1016 []byte

// ★ 1017（2026-12-21 余额归一化路由与访问套餐轮）：
//
//	credentials 余额归一化四列（balance_expiring_usd / balance_expires_at /
//	balance_period_value_usd / balance_spend_mode）＋ access_packages /
//	access_package_members / access_package_grants / access_package_prices 四表。
//	★ 幂等：ADD COLUMN IF NOT EXISTS ＋ CREATE TABLE/INDEX IF NOT EXISTS ＋
//	约束 DO 块 ＋ 自登记 ON CONFLICT DO UPDATE ⇒ 重放安全；有配套 down 件。
//
//go:embed embeddata/startup/1017_balance_routing_and_access_packages.sql
var balanceRoutingAndAccessPackages1017 []byte

//go:embed embeddata/startup/1017_balance_routing_and_access_packages.down.sql
var balanceRoutingAndAccessPackages1017Down []byte

// ★ 1018（2026-12-23 管理台三级额度与用量轮）：
//
//	period_quota_policies 表（tenant/org/user 三级 daily/weekly/monthly
//	周期性额度策略）；CREATE TABLE/INDEX IF NOT EXISTS ＋ 自登记 ON CONFLICT
//	⇒ 重放安全；有配套 down 件。
//
//go:embed embeddata/startup/1018_period_quota_policies.sql
var periodQuotaPolicies1018 []byte

//go:embed embeddata/startup/1018_period_quota_policies.down.sql
var periodQuotaPolicies1018Down []byte

// ★ 1019（2026-12-25 T-05 / S-W4 P0）：
//
//	models_canonical.residency 模型归属标签（local/domestic_cloud/overseas/unknown），
//	供安全内核 P5 出域闸使用；ADD COLUMN IF NOT EXISTS ＋ 约束 DO 块 ＋ 自登记
//	⇒ 重放安全；有配套 down 件。
//
//go:embed embeddata/startup/1019_model_residency.sql
var modelResidency1019 []byte

//go:embed embeddata/startup/1019_model_residency.down.sql
var modelResidency1019Down []byte

//go:embed embeddata/startup/1021_scoped_mcp.sql
var scopedMCP1021 []byte

//go:embed embeddata/startup/1021_scoped_mcp.down.sql
var scopedMCP1021Down []byte

//go:embed embeddata/startup/1022_period_quota_reservations.sql
var periodQuotaReservations1022 []byte

//go:embed embeddata/startup/1022_period_quota_reservations.down.sql
var periodQuotaReservations1022Down []byte

//go:embed embeddata/startup/1023_credentials_rpm_and_concurrent_mode.sql
var credentialsRpmAndConcurrent1023 []byte

//go:embed embeddata/startup/1023_credentials_rpm_and_concurrent_mode.down.sql
var credentialsRpmAndConcurrent1023Down []byte

// ★ 1004A/1004B（2026-12-03 L309 轮补投递腿）：默认组织支持 + 强制组织归属。
//
//	★ 09641a5fc 引入（三级钱包扣费配套）但全投递通道未登记 ⇒ 升级库与新装库
//	都建不出 is_default 列 ⇒ maas/deduct_three_tier.go:49 的
//	`default_org.is_default = true` JOIN 直接 42P01。幂等 DDL ＋ 自带
//	BEGIN/COMMIT ＋ SET LOCAL 锁守卫 ⇒ 重放无害。无 down 件（沿 canonical 现状）。
//	1004B（org_id NOT NULL）沿文件头自述为「P1 可选」——登记投递腿 ≠ 立即执行，
//	apply 时序仍受部署窗口控制。
//
//go:embed embeddata/startup/1004A_default_org_support.sql
var defaultOrgSupport1004A []byte

//go:embed embeddata/startup/1004B_enforce_org_not_null.sql
var enforceOrgNotNull1004B []byte

// ★ 1000-1002（2026-11-26 上游计费 P0 轮）：计费状态追踪/账单付款追踪/重试队列。
//
//	★ 上游已把三条登记进安装器 TSV 清单（manifest 411 → 412）⇒ 五点同步补全：
//	embeddata 副本 ＋ go:embed ＋ embeddedSQLFiles ＋ StartupFiles ＋ parity 豁免。
//	★ 三条自带 BEGIN/COMMIT 事务包裹 ＋ 5s lock_timeout 守卫（999a/999d 口径）。
//
//go:embed embeddata/startup/1000_billing_status_and_credit_limit.sql
var billingStatusCreditLimit1000 []byte

//go:embed embeddata/startup/1000_billing_status_and_credit_limit.down.sql
var billingStatusCreditLimit1000Down []byte

//go:embed embeddata/startup/1001_bill_payment_tracking.sql
var billPaymentTracking1001 []byte

//go:embed embeddata/startup/1001_bill_payment_tracking.down.sql
var billPaymentTracking1001Down []byte

//go:embed embeddata/startup/1002_billing_retry_queue.sql
var billingRetryQueue1002 []byte

//go:embed embeddata/startup/1002_billing_retry_queue.down.sql
var billingRetryQueue1002Down []byte

//go:embed embeddata/startup/492_channels_customers.sql
var channelsCustomers492 []byte

//go:embed embeddata/startup/492_channels_customers.down.sql
var channelsCustomers492Down []byte

// 1003（2026-11-27 三级配额制轮）：组织层级 + 组织/用户积分钱包。
//
//	租户→组织→用户三级额度链的数据面：organizations ＋ users.org_id
//	＋ org_credit_wallets ＋ user_credit_wallets（范式 = 007 钱包 + 1000 信用额度/策略）。
//
//go:embed embeddata/startup/1003_org_hierarchy_and_wallets.sql
var orgHierarchyWallets1003 []byte

//go:embed embeddata/startup/1003_org_hierarchy_and_wallets.down.sql
var orgHierarchyWallets1003Down []byte

// 1004（2026-11-27 三级配额制轮）：三级模型过滤。
//
//	tenant_model_policies.mode（allow/deny 双模，缺省 deny=既有语义）＋
//	org_model_policies / user_model_policies（组织/用户级策略表，
//	范式 = 024 tenant_model_policies：软删 + active 视图 + 审计触发器）。
//
//go:embed embeddata/startup/1004_three_tier_model_policies.sql
var threeTierModelPolicies1004 []byte

//go:embed embeddata/startup/1004_three_tier_model_policies.down.sql
var threeTierModelPolicies1004Down []byte

// 1005（2026-11-27 三级配额制 P1-b）：users.roles 多角色数组。
//
//	role 保留为主角色（存量兼容）；roles 空 = 有效集回落 [role]。
//
//go:embed embeddata/startup/1005_user_roles_array.sql
var userRolesArray1005 []byte

//go:embed embeddata/startup/1005_user_roles_array.down.sql
var userRolesArray1005Down []byte

//go:embed embeddata/startup/1006_drop_orphan_v1_promote_function.sql
var dropOrphanV1PromoteFunction1006 []byte

//go:embed embeddata/startup/1006_drop_orphan_v1_promote_function.down.sql
var dropOrphanV1PromoteFunction1006Down []byte

//go:embed embeddata/startup/1007_credential_capabilities_multiprotocol.sql
var credentialCapabilitiesMultiprotocol1007 []byte

//go:embed embeddata/startup/1007_credential_capabilities_multiprotocol.down.sql
var credentialCapabilitiesMultiprotocol1007Down []byte

//go:embed embeddata/startup/1008_billing_system_tables.sql
var billingSystemTables1008 []byte

//go:embed embeddata/startup/1008_billing_system_tables.down.sql
var billingSystemTables1008Down []byte

//go:embed embeddata/startup/1009_vapeur_claude_stream_unblock.sql
var vapeurClaudeStreamUnblock1009 []byte

//go:embed embeddata/startup/1009_vapeur_claude_stream_unblock.down.sql
var vapeurClaudeStreamUnblock1009Down []byte

//go:embed embeddata/startup/1010_vapeur_gemini_protocol.sql
var vapeurGeminiProtocol1010 []byte

//go:embed embeddata/startup/1010_vapeur_gemini_protocol.down.sql
var vapeurGeminiProtocol1010Down []byte

// ★ 999e（2026-12-02 12h 修订审计轮 · 安装器五点补全）：resellers 表。
//
//	★ 去重说明（2026-12-03 L309 轮）：本套 go:embed 声明与 272107da5 引入的
//	1990 行处那套【完全重复】（同变量名 + 同 map 条目 ⇒ redeclared 编译错、
//	duplicate map key）⇒ 按先来后到保留 1990 行处那套（嵌在 999d 与 633 之间、
//	按迁移号排序），本处只留这行注释防再犯——两笔引入提交（eaf7bab31 08:45 /
//	272107da5 11:09）各自补接线时没有先 grep 变量名。
//
//go:embed embeddata/startup/983_request_metrics.sql
var requestMetrics983 []byte

//go:embed embeddata/startup/983_request_metrics.down.sql
var requestMetrics983Down []byte

// ★ 983b（2026-11-24 12h 修订审计轮）：request_metrics 补记原始模型名列。
//
//	原名 994_add_raw_model_name：与 994_session_analytics_owner_key_and_close_path
//	撞号，且任何通道都没登记 ⇒ 该列在生产上不存在 ⇒ 写入必然 42703。
//	★ 第二轮改号 994 → 1000（四位数对门隐形，被拦）→ 973（★ 逆序依赖：
//	973 < 983 而两条自动枚举通道只按号排序 ⇒ 离线升级中止 / 建表但无列）
//	★ ⇒ 最终取 **983b**（主号+字母后缀，仓内既有合法记法）：
//	versionPrefix 解析成 983 ⇒ 同号按文件名 ⇒ 排在 983 建表件之后。
//
//go:embed embeddata/startup/983b_add_raw_model_name.sql
var addRawModelName983b []byte

//go:embed embeddata/startup/983b_add_raw_model_name.down.sql
var addRawModelName983bDown []byte

// ★ 983c（2026-11-24 12h 修订审计轮第二轮）：request_metrics 补复合游标索引。
//
//	processor.go 的 watermarkSQL 按 (occurred_at DESC, request_id DESC) 取水位线，
//	★ 每批跑一次 ⇒ 而该索引从来不存在（迁移 983 的 11 个索引里没有它）
//	⇒ 2026-11-24 生产只读 EXPLAIN 实测：全表并行扫描 + top-N 排序
//	⇒ 340,904 行时 26,572 buffers / 117ms 每批。
//
//go:embed embeddata/startup/983c_add_occurred_cursor_index.sql
var addOccurredCursorIndex983c []byte

//go:embed embeddata/startup/983c_add_occurred_cursor_index.down.sql
var addOccurredCursorIndex983cDown []byte

//go:embed embeddata/startup/983j_request_metrics_973_repair.sql
var requestMetricsRepair983j []byte

//go:embed embeddata/startup/983j_request_metrics_973_repair.down.sql
var requestMetricsRepair983jDown []byte

//go:embed embeddata/startup/983k_request_metrics_daily_summary.sql
var requestMetricsDailySummary983k []byte

//go:embed embeddata/startup/983k_request_metrics_daily_summary.down.sql
var requestMetricsDailySummary983kDown []byte

//go:embed embeddata/startup/983l_request_metrics_daily_board.sql
var requestMetricsDailyBoard983l []byte

//go:embed embeddata/startup/983l_request_metrics_daily_board.down.sql
var requestMetricsDailyBoard983lDown []byte

//go:embed embeddata/startup/983m_request_metrics_daily_history.sql
var requestMetricsDailyHistory983m []byte

//go:embed embeddata/startup/983m_request_metrics_daily_history.down.sql
var requestMetricsDailyHistory983mDown []byte

//go:embed embeddata/startup/983n_request_metrics_daily_tenant_history.sql
var requestMetricsDailyTenantHistory983n []byte

//go:embed embeddata/startup/983n_request_metrics_daily_tenant_history.down.sql
var requestMetricsDailyTenantHistory983nDown []byte

//go:embed embeddata/startup/983o_request_metrics_daily_history_details.sql
var requestMetricsDailyHistoryDetails983o []byte

//go:embed embeddata/startup/983o_request_metrics_daily_history_details.down.sql
var requestMetricsDailyHistoryDetails983oDown []byte

//go:embed embeddata/startup/983p_request_metrics_history_pages.sql
var requestMetricsHistoryPages983p []byte

//go:embed embeddata/startup/983p_request_metrics_history_pages.down.sql
var requestMetricsHistoryPages983pDown []byte

//go:embed embeddata/startup/983q_request_metrics_board_hours.sql
var requestMetricsBoardHours983q []byte

//go:embed embeddata/startup/983q_request_metrics_board_hours.down.sql
var requestMetricsBoardHours983qDown []byte

//go:embed embeddata/startup/983r_request_metrics_board_hour_distributions.sql
var requestMetricsBoardHourDistributions983r []byte

//go:embed embeddata/startup/983r_request_metrics_board_hour_distributions.down.sql
var requestMetricsBoardHourDistributions983rDown []byte

// ★ 055-058（2026-11-23 团队层级预算基础设施 W2-Q2）：团队族四表。
//
//	★ 这四条**只建了 canonical + embeddata 双副本**，却没登记进任何通道
//	  （StartupFiles / embeddedSQLFiles / tsv 全缺）⇒ 新装库与升级库都拿不到
//	  ⇒ 团队族四张表**从来没被任何通道建过** ⇒ maas/team_budget_gate 读不到表。
//	★ 提交说明里写的「字节一致性：双副本」「交付渠道覆盖」与实际不符 ⇒ 本轮补齐接线。
//
//go:embed embeddata/startup/055_teams_table.sql
var teamsTable055 []byte

//go:embed embeddata/startup/055_teams_table.down.sql
var teamsTable055Down []byte

//go:embed embeddata/startup/056_user_teams.down.sql
var userTeams056Down []byte

//go:embed embeddata/startup/057_api_keys_team_id.sql
var apiKeysTeamID057 []byte

//go:embed embeddata/startup/057_api_keys_team_id.down.sql
var apiKeysTeamID057Down []byte

//go:embed embeddata/startup/058_team_budgets.down.sql
var teamBudgets058Down []byte

//go:embed embeddata/startup/056_user_teams.sql
var userTeams056 []byte

//go:embed embeddata/startup/058_team_budgets.sql
var teamBudgets058 []byte

// ★ 984（2026-11-24 P1 会话宇宙探测误杀修复轮）：会话宇宙谓词加「真实计费豁免」
//
//	—— 有真实计费的会话不再因 owner 名字命中探测正则而被剔（根因：
//	(^deployment-gate) 正则误杀真实 agent 流量）。四个物化视图重建 + 15 索引重建。
//
//go:embed embeddata/startup/984_session_universe_cost_aware_probe_scope.sql
var sessionUniverseCostAwareProbeScope984 []byte

//go:embed embeddata/startup/984_session_universe_cost_aware_probe_scope.down.sql
var sessionUniverseCostAwareProbeScope984Down []byte

// ★ 989（2026-11-23 L20 修红轮）：会话分析族记账连续性修复 —— 981 的文件缺
//
//	schema_migrations 自登记行 ⇒ 211 的记账链在 980 与 990 之间断一格。
//	守卫式回填（981 头产物在场才记账）+ 自登记（≥952 约定）。
//
//go:embed embeddata/startup/989_migration_ledger_session_analytics_981_repair.sql
var migrationLedgerSessionAnalytics981Repair989 []byte

//go:embed embeddata/startup/989_migration_ledger_session_analytics_981_repair.down.sql
var migrationLedgerSessionAnalytics981Repair989Down []byte

//go:embed embeddata/startup/982_provider_call_attempts.sql
var providerCallAttempts982 []byte

//go:embed embeddata/startup/982_provider_call_attempts.down.sql
var providerCallAttempts982Down []byte

//go:embed embeddata/startup/987_provider_invoice_evidence.sql
var providerInvoiceEvidence987 []byte

//go:embed embeddata/startup/987_provider_invoice_evidence.down.sql
var providerInvoiceEvidence987Down []byte

//go:embed embeddata/startup/985_request_reconciliation_links.sql
var requestReconciliationLinks985 []byte

//go:embed embeddata/startup/985_request_reconciliation_links.down.sql
var requestReconciliationLinks985Down []byte

//go:embed embeddata/startup/986_provider_attempt_media_usage.sql
var providerAttemptMediaUsage986 []byte

//go:embed embeddata/startup/986_provider_attempt_media_usage.down.sql
var providerAttemptMediaUsage986Down []byte

//go:embed embeddata/startup/988_provider_invoice_usage_buckets.sql
var providerInvoiceUsageBuckets988 []byte

//go:embed embeddata/startup/988_provider_invoice_usage_buckets.down.sql
var providerInvoiceUsageBuckets988Down []byte

//go:embed embeddata/startup/925_supplier_contract_rates.sql
var supplierContractRates925 []byte

//go:embed embeddata/startup/925_supplier_contract_rates.down.sql
var supplierContractRates925Down []byte

// ★ 960（2026-11-12 批判复审轮）：迁移记账连续性修复 —— 950/951/957/958 四个
//
//	迁移文件缺 schema_migrations 自登记行 ⇒ 211/245/252 记账链三处断层；
//	守卫式回填（对象在场才记账）+ 自登记纪律门（≥952 必须自登记）。
//
//go:embed embeddata/startup/960_migration_ledger_continuity_repair.sql
var migrationLedgerContinuityRepair960 []byte

//go:embed embeddata/startup/960_migration_ledger_continuity_repair.down.sql
var migrationLedgerContinuityRepair960Down []byte

// ★ 953（2026-11-09 恢复检测及时性优化）：models_canonical.featured 列。
//
//	增加 featured 布尔列用于标记需要优先探测的模型（免费/入门级模型），
//	以减少「上游已恢复但系统 ~24h 未感知」问题。featured 模型会被更频繁地探测。
//
//go:embed embeddata/startup/953_models_canonical_featured.sql
var modelsCanonicalFeatured953 []byte

//go:embed embeddata/startup/953_models_canonical_featured.down.sql
var modelsCanonicalFeatured953Down []byte

//go:embed embeddata/startup/954_probe_lane_trace_events.sql
var probeLaneTraceEvents954 []byte

//go:embed embeddata/startup/954_probe_lane_trace_events.down.sql
var probeLaneTraceEvents954Down []byte

// ★ 955（2026-11-09 模型指纹验证增强轮）：被动式模型指纹基线表。
//
//	从真实用户流量聚合的 (凭据×模型) 行为基线（TTFT/ITT 分布/吞吐 +
//	Token 签名 + 内容特征），供 domains/modelcredibility.EvaluatePassive
//	做零成本、难规避的持续渗水检测（被动为主、主动探针为辅）。
//
//go:embed embeddata/startup/955_passive_model_fingerprints.sql
var passiveModelFingerprints955 []byte

//go:embed embeddata/startup/955_passive_model_fingerprints.down.sql
var passiveModelFingerprints955Down []byte

// ★ 918（2026-11-23 956 断链修复轮，★ 排在 956 之前）：
//
//	把 minimax-m3.1-flash 播种进 models_canonical 的**标准目录**集合
//	（source='seed-standard-rollout'）。
//	★ 为什么需要它：956 只 UPDATE `featured = true` ⇒ 它要求这一行**已经存在**
//	  ⇒ 而这一行的**唯一创建者**是 sql/schema/02-seed.sql ⇒ ★ 新装库里
//	  956 先于种子执行时这一行不存在 ⇒ 956 是 no-op ⇒ 956 断链。
//	★ 这不是新增产品口径：sql/schema/02-seed.sql 头注自述「迁移文件才是真源、
//	  种子只镜像迁移链的前提」⇒ 播种＝让种子追上已发布迁移的断言。
//	★ 生产上是纯 no-op：ON CONFLICT (canonical_name) DO NOTHING
//	  ⇒ 不覆盖 discovery 同步进来的那行。
//
// ★ 956（2026-11-10 上游恢复检测及时性轮）：minimax-m3.1-flash 标 featured。
//   判据 = 实测有 24h 真实业务流量（110 次）的免费模型（免费面 24h 有流量的
//   canonical 只有 glm-5.3-flash 与本项两个）。
//   配套代码改动在 bg/model_tier.go：装载 featured canonical 时展开
//   provider_models.raw_model_name 变体（只比裸名 ⇒ namespaced 免费对零效果）。

//go:embed embeddata/startup/956_minimax_m31_flash_featured.sql
var minimaxM31FlashFeatured956 []byte

//go:embed embeddata/startup/956_minimax_m31_flash_featured.down.sql
var minimaxM31FlashFeatured956Down []byte

// ★ 957（2026-11-11 闭集门第三次复发轮）：self_check_runs.error_type 的
//   CHECK 闭集再补一个 kind —— `rate_limit_observed`（审计 F50 轮加的
//   `errorsx.KindRateLimitObserved`）。
//   ★ 缺它 ⇒ 上游用请求侧 4xx 回限流形态正文时，finalizeRun 的 UPDATE 被
//     DB 以 23514 拒绝 ⇒ 整条回滚 ⇒ run 行停在半写态 ⇒ 这次自检在系统里
//     「根本没发生过」，但调度器以为发生过。
//   ★ 这是「镜像面没跟上」家族的第三次复发（929 补 6 个 ⇒ 930 补
//     model_unavailable ⇒ 957 补 rate_limit_observed）。

//go:embed embeddata/startup/957_self_check_error_type_kind_closure_rate_limit_observed.sql
var selfCheckErrorTypeKindClosureRateLimitObserved957 []byte

//go:embed embeddata/startup/957_self_check_error_type_kind_closure_rate_limit_observed.down.sql
var selfCheckErrorTypeKindClosureRateLimitObserved957Down []byte

// ★ 921（2026-10-29 输出合规误报轮）：拦截审核工作台。
//   - sanitize_block_reviews 追加 session_id / label / label_comment /
//     labeled_by / labeled_at（末尾追加，既有列序不变）；
//   - 新表 sanitize_block_evidence：被拦内容的**有界摘录**（原始会话内容），
//     带 7 天 TTL（★ 单独一张表 ⇒ 917 的「审核记录表不含载荷原文」契约不破）；
//   - sanitize_egress_releases.source 的 CHECK 扩一个取值 'auto_label'。
//
//go:embed embeddata/startup/921_sanitize_block_workbench.sql
var sanitizeBlockWorkbench921 []byte

//go:embed embeddata/startup/921_sanitize_block_workbench.down.sql
var sanitizeBlockWorkbench921Down []byte

// ★ 922（2026-10-29 模型可信度轮）：模型可信度（防掺水）体系的两张新表
//
//	—— provider_model_credibility（当前判定）+ provider_model_credibility_runs
//	（判定历史）；顺带补齐 provider_quality_profiles 的 reliability_score /
//	calculated_at 两列（migration 435 遗漏、pg_dump 基线里有 ⇒ 只跑迁移的
//	全新安装会缺列，internal/quality 的 INSERT 会 42703）。
//
//go:embed embeddata/startup/922_model_credibility.sql
var modelCredibility922 []byte

//go:embed embeddata/startup/922_model_credibility.down.sql
var modelCredibility922Down []byte

// ★ 923（2026-10-29 记账补齐轮）：把 900~920 这 20 条迁移补登记进
//
//	public.schema_migrations（人读台账）—— 只补记账，不改任何 schema 对象。
//	★ 幂等：ON CONFLICT (version) DO NOTHING ⇒ 重复执行不写重行。
//
//go:embed embeddata/startup/923_schema_migrations_ledger_backfill.sql
var schemaMigrationsLedgerBackfill923 []byte

//go:embed embeddata/startup/923_schema_migrations_ledger_backfill.down.sql
var schemaMigrationsLedgerBackfill923Down []byte

//go:embed embeddata/startup/915_recent_cache_hit_rate.sql
var recentCacheHitRate915 []byte

//go:embed embeddata/startup/915_recent_cache_hit_rate.down.sql
var recentCacheHitRate915Down []byte

//go:embed embeddata/startup/859_tighten_pii_phone_intl_regex.sql
var tightenPiiPhoneIntlRegex859 []byte

//go:embed embeddata/startup/852_models_canonical_column_set_reconcile.sql
var modelsCanonicalColumnSetReconcile852 []byte

// 489/490 (wired 2026-10-20)：853 自己在文件头声明依赖「489/490_credential_probe_queue_*」
// （队列表本体），而**那两条从未进入 fresh-install 链** ⇒ 新装环境在 853 处报
//
//	ERROR:  relation "public.credential_probe_queue" does not exist
//
// 并**中止整个安装**（真库临时库实测，2026-10-20；pristine HEAD 同样失败 ⇒ 既有缺陷）。
// 489 是「startup mirror of domain migrations 343/347/349」，490 补齐运行时列；
// 两条都幂等（CREATE TABLE IF NOT EXISTS / ADD COLUMN IF NOT EXISTS /
// CREATE INDEX IF NOT EXISTS），且自包含（不引用其它关系）⇒ 可直接登记。
// 853 的 runner 注释本来就写着「once 489/490 create the queue」—— 事实是它们没被登记。
//
//go:embed embeddata/startup/489_credential_probe_queue_startup_backfill.sql
var credentialProbeQueueStartupBackfill489 []byte

//go:embed embeddata/startup/490_credential_probe_queue_runtime_columns.sql
var credentialProbeQueueRuntimeColumns490 []byte

//go:embed embeddata/startup/853_credential_probe_queue_automatic.sql
var credentialProbeQueueAutomatic853 []byte

//go:embed embeddata/startup/854_session_turns_advisory_lock_key.sql
var sessionTurnsAdvisoryLockKey854 []byte

//go:embed embeddata/startup/855_session_analytics_time_window.sql
var sessionAnalyticsTimeWindow855 []byte

//go:embed embeddata/startup/857_analyze_columnar_staleness_gate.sql
var analyzeColumnarStalenessGate857 []byte

//go:embed embeddata/startup/858_request_logs_final_success_gsid_idx.sql
var requestLogsFinalSuccessGsidIdx858 []byte

//go:embed embeddata/startup/829_bodies_columnar_rollback.sql
var bodiesColumnarRollback829 []byte

//go:embed embeddata/startup/835_modality_verify_probe_ledger.sql
var modalityVerifyProbeLedger835 []byte

//go:embed embeddata/startup/834_supplier_errors_base_tables.sql
var supplierErrorsBaseTables834 []byte

//go:embed embeddata/startup/836_supplier_errors_heap_reassert.sql
var supplierErrorsHeapReassert836 []byte

// embeddedSQLFiles 是 installer 内嵌 SQL 的唯一清单：copySQLBackup 与 setupSQLDir
// 共用，避免两份 map 漂移（曾发生 632 拷入 embeddata 却没接线的静默丢失）。
// 新增迁移时：embeddata/startup/ 放文件 → 此处加条目 → runner.go StartupFiles
// 同步登记；stats_migrations_test.go 的双向对账会同时守住两个方向。
var embeddedSQLFiles = map[string][]byte{
	"00-prereqs.sql": sqlPrereqs,
	"01-schema.sql":  sqlSchema,
	"02-seed.sql":    sqlSeed,
	"startup/392_candidate_failure_logs_monthly_partition.sql":                       candidateFailureLogsMonthlyPartitionMigration392,
	"startup/805_session_dim_reconcile.sql":                                          sessionDimReconcileMigration805,
	"startup/471_session_summaries_archival.sql":                                     sessionSummariesArchivalMigration471,
	"startup/426_task_type_centroids.sql":                                            taskTypeCentroidsMigration426,
	"startup/470_cache_metrics.sql":                                                  cacheMetricsMigration470,
	"startup/472_cache_metrics_partitions.sql":                                       cacheMetricsPartitionsMigration472,
	"startup/456_session_v2_display_columns.sql":                                     sessionV2DisplayColumnsMigration456,
	"startup/467_sessions_title_user_tags.sql":                                       sessionsTitleUserTagsMigration467,
	"startup/351_session_analytics_tables.sql":                                       sessionAnalyticsTablesMigration351,
	"startup/487_request_logs_add_system_fingerprint.sql":                            requestLogsAddSystemFingerprintMigration487,
	"startup/388_billing_cancellation_audit.sql":                                     billingCancellationAuditMigration388,
	"startup/484_request_logs_hot_add_status_code.sql":                               requestLogsHotAddStatusCodeMigration484,
	"startup/486_credential_model_bindings_add_probe_revert_at.sql":                  credentialModelBindingsProbeRevertAt486,
	"startup/491_request_logs_queue_timestamps.sql":                                  requestLogsQueueTimestampsMigration491,
	"startup/510_request_type.sql":                                                   requestTypeMigration510,
	"startup/532_request_logs_final_success.sql":                                     requestLogsFinalSuccessMigration532,
	"startup/542_request_logs_token_band.sql":                                        requestLogsTokenBandMigration542,
	"startup/543_request_logs_discard_events.sql":                                    requestLogsDiscardEventsMigration543,
	"startup/485_request_logs_add_raw_model_name.sql":                                requestLogsAddRawModelNameMigration485,
	"startup/806_session_bodies_partitions_heap.sql":                                 sessionBodiesPartitionsHeapMigration806,
	"startup/640_session_turns_protocol_fields.sql":                                  sessionTurnsProtocolFieldsMigration640,
	"startup/478_auto_route_affinity.sql":                                            autoRouteAffinityMigration478,
	"startup/511_state_transitions_table.sql":                                        requestJourneyMigration511,
	"startup/515_state_transitions_seq_unique.sql":                                   requestJourneyMigration515,
	"startup/516_durable_llm_tasks.sql":                                              durableLlmTasksMigration516,
	"startup/520_durable_task_settlement_intents.sql":                                durableTaskSettlementIntentsMigration520,
	"startup/521_repair_state_transitions_tenant.sql":                                requestJourneyMigration521,
	"startup/530_request_journey_contract.sql":                                       requestJourneyMigration530,
	"startup/531_request_journey_tenant_uniqueness.sql":                              requestJourneyMigration531,
	"startup/535_candidate_failure_logs_atomic_promote.sql":                          candidateFailureLogsAtomicPromoteMigration535,
	"startup/517_handoff_pending_confirmations.sql":                                  handoffPendingConfirmationsMigration517,
	"startup/527_handoff_durable_goal_state.sql":                                     handoffDurableGoalStateMigration527,
	"startup/534_handoff_logs_hot_columnar.sql":                                      handoffLogsHotColumnarMigration534,
	"startup/612_native_responses_capability.sql":                                    nativeResponsesCapabilityMigration612,
	"startup/536_stats_analytics_foundation.sql":                                     statsMigration536,
	"startup/537_usage_facts.sql":                                                    statsMigration537,
	"startup/539_stats_reconciliation_tenant.sql":                                    statsMigration539,
	"startup/540_stats_event_inbox_consumer.sql":                                     statsMigration540,
	"startup/541_candidate_binding_scope_revision.sql":                               statsMigration541,
	"startup/544_stats_adjustments_alignment.sql":                                    statsMigration544,
	"startup/545_stats_reconciliation_phantom_resolution.sql":                        statsMigration545,
	"startup/546_stats_reconciliation_diffs_unique.sql":                              statsMigration546,
	"startup/547_session_project_attribution.sql":                                    statsMigration547,
	"startup/548_stats_reconciliation_diffs_identity.sql":                            statsMigration548,
	"startup/550_session_title_states_expand.sql":                                    sessionTitleStatesMigration550,
	"startup/551_session_title_states_indexes.sql":                                   sessionTitleStatesMigration551,
	"startup/552_request_journey_durable_outbox.sql":                                 requestJourneyMigration552,
	"startup/553_approval_resume_claim.sql":                                          approvalResumeMigration553,
	"startup/554_goal_runs.sql":                                                      goalRunsMigration554,
	"startup/555_goal_run_actions_lease_fencing.sql":                                 goalRunActionsLeaseFencingMigration555,
	"startup/560_session_summaries_tenant_uniqueness.sql":                            sessionSummariesTenantUniquenessMigration560,
	"startup/561_request_logs_view_origin_actor.sql":                                 requestLogsViewOriginActorMigration561,
	"startup/562_fix_request_logs_bodies_partitions_heap.sql":                        fixRequestLogsBodiesPartitionsHeapMigration562,
	"startup/563_session_summary_trigger_on_hot.sql":                                 sessionSummaryTriggerOnHotMigration563,
	"startup/564_session_summary_backfill_safe.sql":                                  sessionSummaryBackfillSafeMigration564,
	"startup/565_cost_usd_pricing_backfill.sql":                                      costUsdPricingBackfillMigration565,
	"startup/566_credentials_governor_revision.sql":                                  credentialsGovernorRevisionMigration566,
	"startup/567_session_analysis_metadata.sql":                                      sessionAnalysisMetadataMigration567,
	"startup/568_credential_priority_flag.sql":                                       credentialPriorityFlagMigration568,
	"startup/569_candidate_binding_scope_revision_canonical.sql":                     candidateBindingScopeRevisionCanonicalMigration569,
	"startup/570_model_offers_insert_priority_passthrough.sql":                       modelOffersInsertPriorityPassthroughMigration570,
	"startup/571_candidate_binding_scope_revision_canonical_priority_hash.sql":       candidateBindingScopeRevisionCanonicalPriorityHashMigration571,
	"startup/573_drop_request_logs_body_columns.sql":                                 dropRequestLogsBodyColumnsMigration573,
	"startup/577_request_logs_view_customer_id.sql":                                  requestLogsViewCustomerIdMigration577,
	"startup/572_session_summary_large_token_ratio.sql":                              sessionSummaryLargeTokenRatioMigration572,
	"startup/600_outbound_body_to_bodies_hot.sql":                                    outboundBodyToBodiesHotMigration600,
	"startup/601_request_logs_bodies_drop_metadata.sql":                              requestLogsBodiesDropMetadataMigration601,
	"startup/602_request_logs_promote_atomic.sql":                                    requestLogsPromoteAtomicMigration602,
	"startup/603_repair_request_logs_schema_consistency.sql":                         repairRequestLogsSchemaConsistencyMigration603,
	"startup/606_session_summaries_agent_expert_tags.sql":                            sessionSummariesAgentExpertTagsMigration606,
	"startup/610_request_class_due_at.sql":                                           requestClassDueAtMigration610,
	"startup/618_request_journey_snapshot_receipts.sql":                              journalSnapshotReceiptsMigration618,
	"startup/614_session_bodies_hot.sql":                                             sessionBodiesHotMigration614,
	"startup/615_session_bodies_hot_promote_function.sql":                            sessionBodiesHotPromoteMigration615,
	"startup/617_candidate_failure_logs_hot_contract.sql":                            candidateFailureLogsHotContractMigration617,
	"startup/803_candidate_failure_logs_hot_column_reconcile.sql":                    candidateFailureLogsHotColumnReconcileMigration803,
	"startup/620_provider_error_details_tenant_scope.sql":                            providerErrorDetailsTenantScopeMigration620,
	"startup/621_provider_error_details_cleanup_index.sql":                           providerErrorDetailsCleanupIndexMigration621,
	"startup/622_provider_error_aggregator_state.sql":                                providerErrorAggregatorStateMigration622,
	"startup/623_journal_snapshot_receipts_projection_base.sql":                      journalSnapshotProjectionBaseMigration623,
	"startup/624_candidate_failure_logs_promote_atomic_v2.sql":                       candidateFailureLogsPromoteAtomicV2Migration624,
	"startup/625_session_bodies_unified_explicit.sql":                                sessionBodiesUnifiedExplicitMigration625,
	"startup/626_session_bodies_hot_promote_reconcile.sql":                           sessionBodiesHotPromoteReconcileMigration626,
	"startup/627_candidate_failure_logs_aggregation_id_unified.sql":                  candidateFailureLogsAggregationIdUnifiedMigration627,
	"startup/628_candidate_failure_logs_promote_atomic_v3.sql":                       candidateFailureLogsPromoteAtomicV3Migration628,
	"startup/629_audit_attachments_cleanup.sql":                                      auditAttachmentsCleanupMigration629,
	"startup/630_session_aggregate_outbox.sql":                                       sessionAggregateOutboxMigration630,
	"startup/631_provider_credential_soft_delete.sql":                                providerCredentialSoftDeleteMigration631,
	"startup/632_audit_attachments_filesystem_cleanup.sql":                           auditAttachmentsFilesystemCleanupMigration632,
	"startup/635_drop_session_turns_unified.sql":                                     dropSessionTurnsUnifiedMigration635,
	"startup/637_session_bodies_unified_today_visible.sql":                           sessionBodiesUnifiedTodayVisibleMigration637,
	"startup/638_session_bodies_promote_guard.sql":                                   sessionBodiesPromoteGuardMigration638,
	"startup/639_provider_error_details_credential.sql":                              providerErrorDetailsCredentialMigration639,
	"startup/644_tuning_views_selfcheck_and_candidate_failure_cache.sql":             tuningViewsSelfcheckCandidateFailureCacheMigration644,
	"startup/645_session_bodies_hot_request_unique_repair.sql":                       sessionBodiesHotRequestUniqueRepairMigration645,
	"startup/646_proxy_management_canonical.sql":                                     proxyManagementCanonicalMigration646,
	"startup/647_goal_client_signal.sql":                                             goalClientSignalMigration647,
	"startup/649_routing_analytics_probe_filter.sql":                                 routingAnalyticsProbeFilterMigration649,
	"startup/650_auto_route_selection_treatment_attribution.sql":                     autoRouteSelectionTreatmentAttributionMigration650,
	"startup/651_provider_quality_hot_rollup.sql":                                    providerQualityHotRollupMigration651,
	"startup/652_system_monitor_fallback_queue.sql":                                  systemMonitorFallbackQueueMigration652,
	"startup/653_archive_credential_model_index_canonical_return.sql":                archiveCredentialModelIndexCanonicalReturnMigration653,
	"startup/654_archive_credential_model_index_detach_drop.sql":                     archiveCredentialModelIndexDetachDropMigration654,
	"startup/655_session_summaries_schema_reconcile.sql":                             sessionSummariesSchemaReconcileMigration655,
	"startup/656_auto_route_selections_hot.sql":                                      autoRouteSelectionsHotMigration656,
	"startup/657_durable_llm_tasks_decision_history.sql":                             durableTasksDecisionHistoryMigration657,
	"startup/658_auto_route_structured_features.sql":                                 autoRouteStructuredFeaturesMigration658,
	"startup/659_legacy_promote_atomic_cte.sql":                                      legacyPromoteAtomicCTEMigration659,
	"startup/660_credential_model_weekly_peak_unique.sql":                            credentialModelWeeklyPeakUniqueMigration660,
	"startup/662_feature_distribution_stats.sql":                                     featureDistributionStatsMigration662,
	"startup/663_training_export.sql":                                                trainingExportMigration663,
	"startup/664_provider_error_details_agg_key_dedup.sql":                           providerErrorDetailsAggKeyDedupMigration664,
	"startup/666_orchestration_and_stats_tables.sql":                                 orchestrationAndStatsTablesMigration666,
	"startup/667_llm_hourly_stats_timestamp_fix.sql":                                 llmHourlyStatsTimestampFixMigration667,
	"startup/668_llm_hourly_stats_final_fix.sql":                                     llmHourlyStatsFinalFixMigration668,
	"startup/669_training_human_annotations.sql":                                     trainingHumanAnnotationsMigration669,
	"startup/670_routing_optimization.sql":                                           routingOptimizationMigration670,
	"startup/671_local_provider_catalog.sql":                                         localProviderCatalogMigration671,
	"startup/672_local_first_title_summary_routing.sql":                              localFirstTitleSummaryRoutingMigration672,
	"startup/673_annotation_stats_empty_table_fix.sql":                               annotationStatsEmptyTableFixMigration673,
	"startup/674_annotation_request_id_unique.sql":                                   annotationRequestIdUniqueMigration674,
	"startup/675_qwen38_family_vendor.sql":                                           qwen38FamilyVendorMigration675,
	"startup/676_routing_opt_active_fix.sql":                                         routingOptActiveFixMigration676,
	"startup/677_session_summaries_canonical_bootstrap.sql":                          sessionSummariesCanonicalBootstrapMigration677,
	"startup/678_request_logs_bodies_hot_unique_repair_and_model_offers_columns.sql": requestLogsBodiesHotUniqueRepairMigration678,
	"startup/679_local_credential_unique.sql":                                        localCredentialUniqueMigration679,
	"startup/680_request_logs_current_month_view_bootstrap.sql":                      requestLogsCurrentMonthViewBootstrapMigration680,
	"startup/681_provider_error_details_fingerprint_restore_8part.sql":               providerErrorDetailsFingerprintRestore8partMigration681,
	"startup/804_credential_model_context_window_columns.sql":                        credentialModelContextWindowColumnsMigration804,
	"startup/682_model_offers_context_window_columns.sql":                            modelOffersContextWindowColumnsMigration682,
	"startup/683_session_dim_ownership_columns.sql":                                  sessionDimOwnershipColumnsMigration683,
	"startup/684_drop_stale_provider_error_tenant_fingerprint.sql":                   dropStaleProviderErrorTenantFingerprintMigration684,
	"startup/685_task_default_routing_tenant_text.sql":                               taskDefaultRoutingTenantTextMigration685,
	"startup/686_fix_session_module_executions_2026_10_bounds.sql":                   fixSessionModuleExecutions2026_10BoundsMigration686,
	"startup/687_fix_473_partition_0800_bounds.sql":                                  fix473Partition0800BoundsMigration687,
	"startup/688_promote_default_retention_align_go_scheduler.sql":                   promoteDefaultRetentionAlignGoSchedulerMigration688,
	"startup/689_candidate_failure_logs_partitions_heap.sql":                         candidateFailureLogsPartitionsHeapMigration689,
	"startup/690_session_summaries_archived_ttl_index.sql":                           sessionSummariesArchivedTTLIndexMigration690,
	"startup/691_proxy_region_policy.sql":                                            proxyRegionPolicyMigration691,
	"startup/692_session_summaries_user_intent_widen.sql":                            sessionSummariesUserIntentWidenMigration692,
	"startup/693_provider_models_canonical_cleared_at.sql":                           providerModelsCanonicalClearedAtMigration693,
	"startup/694_partition_ensure_timezone.sql":                                      partitionEnsureTimezoneMigration694,
	"startup/695_request_logs_promote_final_success_self_heal.sql":                   requestLogsPromoteFinalSuccessSelfHealMigration695,
	"startup/696_request_logs_view_system_fingerprint.sql":                           requestLogsViewSystemFingerprintMigration696,
	"startup/697_request_logs_promote_system_fingerprint.sql":                        requestLogsPromoteSystemFingerprintMigration697,
	"startup/698_promote_hot_partition_timezone_pin.sql":                             promoteHotPartitionTimezonePinMigration698,
	"startup/699_supplier_errors_ensure_timezone_pin.sql":                            supplierErrorsEnsureTimezonePinMigration699,
	"startup/700_request_logs_view_raw_model_name.sql":                               requestLogsViewRawModelNameMigration700,
	"startup/701_credential_balance_floor.sql":                                       credentialBalanceFloorMigration701,
	"startup/703_supplier_errors_promote_timezone_pin.sql":                           supplierErrorsPromoteTimezonePinMigration703,
	"startup/706_session_family_s1a.sql":                                             sessionFamilyS1aMigration706,
	"startup/707_session_turns_s1a.sql":                                              sessionTurnsS1aMigration707,
	"startup/708_session_bodies_s1a.sql":                                             sessionBodiesS1aMigration708,
	"startup/711_hosted_tasks.sql":                                                   hostedTasksMigration711,
	"startup/712_session_mirror_outbox.sql":                                          sessionMirrorOutboxMigration712,
	"startup/713_session_turns_cost_precision.sql":                                   sessionTurnsCostPrecisionMigration713,
	"startup/704_plan_quota_probe_backoff.sql":                                       planQuotaProbeBackoffMigration704,
	"startup/705_request_logs_reattach_detached_partitions.sql":                      requestLogsReattachDetachedPartitionsMigration705,
	"startup/709_work_type_route_coverage.sql":                                       workTypeRouteCoverageMigration709,
	"startup/710_request_logs_view_session_family_v2.sql":                            requestLogsViewSessionFamilyV2Migration710,
	"startup/714_partition_timezone_pin_remaining.sql":                               partitionTimezonePinRemainingMigration714,
	"startup/715_route_incidents_pending_state.sql":                                  routeIncidentsPendingStateMigration715,
	"startup/716_unify_probe_health_views.sql":                                       unifyProbeHealthViewsMigration716,
	"startup/717_request_logs_hot_column_alignment.sql":                              requestLogsHotColumnAlignmentMigration717,
	"startup/718_drop_redundant_indexes_and_add_ttl_indexes.sql":                     dropRedundantIndexesMigration718,
	"startup/719_unify_ensure_shadowed_indexes_and_parent_index_owner.sql":           unifyEnsureShadowedIndexesMigration719,
	"startup/720_rls_policy_vocabulary_unification.sql":                              rlsPolicyVocabularyUnificationMigration720,
	"startup/721_credential_balance_source_and_error.sql":                            credentialBalanceSourceAndErrorMigration721,
	"startup/722_durable_family_schema_convergence.sql":                              durableFamilySchemaConvergenceMigration722,
	"startup/723_rls_enable_attachments_and_cfl_old.sql":                             rlsEnableAttachmentsAndCflOldMigration723,
	"startup/724_task_type_corrections.sql":                                          taskTypeCorrectionsMigration724,
	"startup/725_r41_request_logs_and_tmp_super_admin_bypass.sql":                    r41RequestLogsSuperAdminBypassMigration725,
	"startup/726_restore_credential_model_index_hot_unique.sql":                      restoreCredentialModelIndexHotUniqueMigration726,
	"startup/730_session_role_hierarchy.sql":                                         sessionRoleHierarchyMigration730,
	"startup/731_auto_route_selection_role_attribution.sql":                          autoRouteSelectionRoleAttributionMigration731,
	"startup/session_turns_hot_bootstrap.sql":                                        sessionTurnsHotBootstrap,
	"startup/733_session_turn_details.sql":                                           sessionTurnDetailsMigration733,
	"startup/734_request_logs_view_details_join.sql":                                 requestLogsViewDetailsJoinMigration734,
	"startup/735_models_canonical_active_folded_unique.sql":                          canonicalFoldedUniqueMigration735,
	"startup/736_maas_rate_multiplier.sql":                                           maasRateMultiplierMigration736,
	"startup/737_maas_reconciliation_findings.sql":                                   maasReconciliationFindingsMigration737,
	"startup/738_view_chain_credits_rate_multiplier.sql":                             viewChainCreditsRateMultiplierMigration738,
	"startup/739_promote_functions_rate_multiplier.sql":                              promoteFunctionsRateMultiplierMigration739,
	"startup/740_view_chain_client_ip.sql":                                           viewChainClientIPMigration740,
	"startup/742_hosted_task_recalled_event.sql":                                     hostedTaskRecalledEventMigration742,
	"startup/743_normalize_provider_protocol.sql":                                    normalizeProviderProtocolMigration743,
	"startup/745_report_snapshots.sql":                                               reportSnapshotsMigration745,
	"startup/746_report_snapshots_internal_dims.sql":                                 reportSnapshotsInternalDimsMigration746,
	"startup/747_session_mirror_outbox_source_claim.sql":                             sessionMirrorOutboxSourceClaimMigration747,
	"startup/748_selfcheck_system_key_tier.sql":                                      selfcheckSystemKeyTierMigration748,
	"startup/750_usage_facts_daily_partition.sql":                                    usageFactsDailyPartitionMigration750,
	"startup/751_usage_facts_partition_tz_pin.sql":                                   usageFactsPartitionTzPinMigration751,
	"startup/752_mock_probe_history.sql":                                             mockProbeHistoryMigration752,
	"startup/753_session_turn_logs_ttl.sql":                                          sessionTurnLogsTTLMigration753,
	"startup/754_archive_request_logs_default.sql":                                   archiveRequestLogsDefaultMigration754,
	"startup/756_request_logs_id_index.sql":                                          requestLogsIDIndexMigration756,
	"startup/757_session_turns_origin_actor_projection.sql":                          sessionTurnsOriginActorProjectionMigration757,
	"startup/758_routeincident_missing_columns.sql":                                  routeincidentMissingColumnsMigration758,
	"startup/759_report_snapshots_grain_dims.sql":                                    reportSnapshotsGrainDimsMigration759,
	"startup/801_session_turn_details_duplicate_drain.sql":                           sessionTurnDetailsDuplicateDrainMigration801,
	"startup/802_session_turn_details_gw_task_id_index.sql":                          sessionTurnDetailsGwTaskIDIndexMigration802,
	"startup/760_analysis_events_inbox_ttl_indexes.sql":                              analysisEventsInboxTTLIndexesMigration760,
	"startup/761_stats_inbox_sync_status_backfill.sql":                               statsInboxSyncStatusBackfillMigration761,
	"startup/762_session_project_backfill_chain.sql":                                 sessionProjectBackfillChainMigration762,
	"startup/763_provider_events_contract.sql":                                       providerEventsContractMigration763,
	"startup/764_request_logs_tenant_ts_index.sql":                                   requestLogsTenantTsIndexMigration764,
	"startup/765_bodies_columnar_storage.sql":                                        bodiesColumnarStorageMigration765,
	"startup/800_provider_endpoint_protocols.sql":                                    providerEndpointProtocolsMigration800,
	"startup/807_request_logs_bodies_hot_drop_duplicate_request_id_index.sql":        requestLogsBodiesHotDropDuplicateRequestIDIndexMigration807,
	"startup/808_request_logs_default_partition.sql":                                 requestLogsDefaultPartitionMigration808,
	"startup/809_instance_release_status_nullable_release_id.sql":                    instanceReleaseStatusNullableReleaseIDMigration809,
	"startup/813_supplier_errors_partitions_heap.sql":                                supplierErrorsPartitionsHeap813,
	"startup/814_adaptive_probe_targets_hot_subquery.sql":                            adaptiveProbeTargetsHotSubquery814,
	"startup/815_request_logs_view_stage_band_cff.sql":                               requestLogsViewStageBandCff815,
	"startup/816_request_logs_view_client_ip_projection.sql":                         requestLogsViewClientIPProjection816,
	"startup/817_request_logs_view_client_ip_semantic_guard.sql":                     requestLogsViewClientIPSemanticGuard817,
	"startup/818_ursm_snapshot_typed_columns.sql":                                    ursmSnapshotTypedColumnsMigration818,
	"startup/821_session_turns_abandoned_marker.sql":                                 sessionTurnsAbandonedMarker820,
	"startup/822_session_summaries_health_pending_index.sql":                         sessionSummariesHealthPendingIndex822,
	"startup/823_session_turns_request_status.sql":                                   sessionTurnsRequestStatus823,
	"startup/824_request_status_rate_limited_projection.sql":                         requestStatusRateLimitedProjection824,
	"startup/825_modality_graded_verification.sql":                                   modalityGradedVerification825,
	"startup/826_model_baseline_price.sql":                                           modelBaselinePrice826,
	"startup/827_modality_verification_progress_view.sql":                            modalityVerificationProgress827,
	"startup/828_supplier_errors_unified_tracked.sql":                                supplierErrorsUnifiedTracked828,
	"startup/831_work_type_route_source.sql":                                         workTypeRouteSource831,
	"startup/832_model_baseline_observation_health.sql":                              modelBaselineObservationHealth832,
	"startup/833_supplier_price_nonneg_check.sql":                                    supplierPriceNonnegCheck833,
	"startup/837_routing_mv_refresh_state.sql":                                       routingMVRefreshState837,
	"startup/838_analyze_skip_frozen_month.sql":                                      analyzeSkipFrozenMonth838,
	"startup/839_autovac_current_month_heap_handoff.sql":                             autovacCurrentMonthHeapHandoff839,
	"startup/840_analyze_stats_throttle_slot.sql":                                    analyzeStatsThrottleSlot840,
	"startup/841_monthly_partition_retention.sql":                                    monthlyPartitionRetention841,
	"startup/842_credential_model_index_latest_bucket_idx.sql":                       credentialModelIndexLatestBucketIdx842,
	"startup/843_candidate_failure_logs_ts_desc_idx.sql":                             candidateFailureLogsTsDescIdx843,
	"startup/844_supplier_view_cache_baseline_columns.sql":                           supplierViewCacheBaselineColumns844,
	"startup/845_stats_event_dedup_join_index.sql":                                   statsEventDedupJoinIndex845,
	"startup/846_session_turns_req_status_backfill_idx.sql":                          sessionTurnsReqStatusBackfillIdx846,
	"startup/847_credential_routing_scope.sql":                                       credentialRoutingScope847,
	"startup/848_billing_unit_and_audio_seconds.sql":                                 billingUnitAndAudioSeconds848,
	"startup/849_session_turns_req_status_backfill_cover_idx.sql":                    sessionTurnsReqStatusBackfillCoverIdx849,
	"startup/850_session_summaries_project_backfill_recent_idx.sql":                  sessionSummariesProjectBackfillRecentIdx850,
	"startup/851_disable_overbroad_pii_ip_address_rule.sql":                          disableOverbroadPiiIpAddressRule851,
	"startup/856_usage_ledger_ts_cover_agg_idx.sql":                                  usageLedgerTsCoverAggIdx856,
	"startup/860_rename_request_logs_family_pending_delete.sql":                      renameRequestLogsFamilyPendingDelete860,
	"startup/861_candidate_failure_view_absorb_session_id.sql":                       candidateFailureViewAbsorbSessionId861,
	"startup/862_partition_family_leading_ts_idx.sql":                                partitionFamilyLeadingTsIdx862,
	"startup/863_handoff_partition_am_aware.sql":                                     handoffPartitionAmAware863,
	"startup/864_model_aliases_bare_raw_name_active_idx.sql":                         modelAliasesBareRawNameActiveIdx864,
	"startup/865_session_bodies_kind_reconcile.sql":                                  sessionBodiesKindReconcile865,
	"startup/866_sanitize_rule_management.sql":                                       sanitizeRuleManagement866,
	"startup/867_session_summaries_last_request_at_idx.sql":                          sessionSummariesLastRequestAtIdx867,
	"startup/868_credential_model_stream_mode.sql":                                   credentialModelStreamMode868,
	"startup/869_promote_session_turns_trace_events.sql":                             promoteSessionTurnsTraceEvents869,
	"startup/870_usage_ledger_recon_cover_idx.sql":                                   usageLedgerReconCover870,
	"startup/871_route_incident_events_created_at_idx.sql":                           routeIncidentEventsCreatedAtIdx871,
	"startup/872_credential_model_index_partitions_heap.sql":                         cmiPartitionsHeap872,
	"startup/873_usage_ledger_ts_cover_cache_agg_idx.sql":                            usageLedgerCoverCacheAgg873,
	"startup/874_session_turns_client_request_id_idx.sql":                            sessionTurnsClientRequestIdIdx874,
	"startup/875_ursm_snapshot_empty_response_rate_5m.sql":                           ursmSnapshotEmptyResponseRate5m875,
	"startup/876_drop_prefix_covered_parent_indexes.sql":                             dropPrefixCoveredParentIndexes876,
	"startup/877_session_turns_search_text_trgm.sql":                                 sessionTurnsSearchTextTrgm877,
	"startup/878_supplier_errors_partition_indexes.sql":                              supplierErrorsPartitionIndexes878,
	"startup/879_drop_session_summaries_redundant_session_key_uidx.sql":              dropSessionSummariesRedundantSessionKeyUidx879,
	"startup/880_session_write_timeout_budget.sql":                                   sessionWriteTimeoutBudget880,
	"startup/881_drop_attack_vectors_embedding_index.sql":                            dropAttackVectorsEmbeddingIndex881,
	"startup/882_request_logs_cost_negative_partial_idx.sql":                         requestLogsCostNegativePartialIdx882,
	"startup/883_session_family_cost_view_metrics.sql":                               sessionFamilyCostViewMetrics883,
	"startup/884_session_family_v_analytics_views.sql":                               sessionFamilyVAnalyticsViews884,
	"startup/890_drop_request_logs_v1_family.sql":                                    dropRequestLogsV1Family890,
	"startup/891_session_turns_cost_negative_partial_idx.sql":                        sessionTurnsCostNegativePartialIdx891,
	"startup/892_ursm_snapshot_slot_daily.sql":                                       ursmSnapshotSlotDaily892,
	"startup/885_session_turns_host_tags.sql":                                        sessionTurnsHostTags885,
	"startup/886_session_bodies_storage_comment.sql":                                 sessionBodiesStorageComment886,
	"startup/887_session_turns_search_text_fts.sql":                                  sessionTurnsSearchTextFTS887,
	"startup/888_session_family_join_index_gaps.sql":                                 sessionFamilyJoinIndexGaps888,
	"startup/889_session_turns_tools_population.sql":                                 sessionTurnsToolsPopulation889,
	"startup/361b_provider_models_source_prelude.sql":                                providerModelsSourcePrelude361b,
	"startup/375_offline_requests_status.sql":                                        offlineRequestsStatus375,
	"startup/376_offline_activation_code.sql":                                        offlineActivationCode376,
	"startup/387_session_analysis_inference.sql":                                     sessionAnalysisInference387,
	"startup/427_task_type_centroids_model.sql":                                      taskTypeCentroidsModel427,
	"startup/893_fresh_install_partition_prereq.sql":                                 freshInstallPartitionPrereq893,
	"startup/894_rebind_candidate_failure_logs_diagnosis_view.sql":                   rebindCandidateFailureLogsDiagnosisView894,
	"startup/895_domain_chain_startup_images.sql":                                    domainChainStartupImages895,
	"startup/896_offline_activation_requests_columns_reassert.sql":                   offlineActivationRequestsColumnsReassert896,
	"startup/897_session_turns_promote_final_success_self_heal.sql":                  sessionTurnsPromoteFinalSuccessSelfHeal897,
	"startup/898_session_bodies_hot_ts_index.sql":                                    sessionBodiesHotTsIndex898,
	"startup/899_session_bodies_promote_body_sink.sql":                               sessionBodiesPromoteBodySink899,
	"startup/900_freediscovery_schema_reassert.sql":                                  freediscoverySchemaReassert900,
	"startup/901_usage_ledger_api_key_id_ts_idx.sql":                                 usageLedgerApiKeyIdTsIdx901,
	"startup/902_stats_event_dedup_pkey_include.sql":                                 statsEventDedupPkeyInclude902,
	"startup/902_stats_event_dedup_pkey_include.down.sql":                            statsEventDedupPkeyInclude902Down,
	"startup/903_sessions_updated_at_session_id_index.sql":                           sessionsUpdatedAtSessionIdIndex903,
	"startup/903_sessions_updated_at_session_id_index.down.sql":                      sessionsUpdatedAtSessionIdIndex903Down,
	"startup/904_inspector_stats_partial_indexes.sql":                                inspectorStatsPartialIndexes904,
	"startup/904_inspector_stats_partial_indexes.down.sql":                           inspectorStatsPartialIndexes904Down,
	"startup/905_turns_session_model_index.sql":                                      turnsSessionModelIndex905,
	"startup/905_turns_session_model_index.down.sql":                                 turnsSessionModelIndex905Down,
	"startup/906_turns_api_key_numeric_partial_index.sql":                            turnsApiKeyNumericPartialIndex906,
	"startup/906_turns_api_key_numeric_partial_index.down.sql":                       turnsApiKeyNumericPartialIndex906Down,
	"startup/907_routing_analytics_source_lateral.sql":                               routingAnalyticsSourceLateral907,
	"startup/907_routing_analytics_source_lateral.down.sql":                          routingAnalyticsSourceLateral907Down,
	"startup/910_routing_analytics_source_hashjoin.sql":                              routingAnalyticsSourceHashJoin910,
	"startup/910_routing_analytics_source_hashjoin.down.sql":                         routingAnalyticsSourceHashJoin910Down,
	"startup/908_route_incident_events_type_created_drop.sql":                        routeIncidentEventTypeCreatedDrop908,
	"startup/908_route_incident_events_type_created_drop.down.sql":                   routeIncidentEventTypeCreatedDrop908Down,
	"startup/909_session_summaries_search_trgm_indexes.sql":                          sessionSummariesSearchTrgmIndexes909,
	"startup/909_session_summaries_search_trgm_indexes.down.sql":                     sessionSummariesSearchTrgmIndexes909Down,
	"startup/911_local_audio_catalog.sql":                                            localAudioCatalog911,
	"startup/912_session_recording_trash.sql":                                        sessionRecordingTrash912,
	"startup/912_session_recording_trash.down.sql":                                   sessionRecordingTrash912Down,
	"startup/913_maas_monthly_bills_coupons.sql":                                     maasMonthlyBillsCoupons913,
	"startup/913_maas_monthly_bills_coupons.down.sql":                                maasMonthlyBillsCoupons913Down,
	"startup/914_session_turns_origin_stage_check.sql":                               sessionTurnsOriginStageCheck914,
	"startup/914_session_turns_origin_stage_check.down.sql":                          sessionTurnsOriginStageCheck914Down,
	"startup/916_session_turns_api_key_ts_index.sql":                                 sessionTurnsAPIKeyTSIndex916,
	"startup/916_session_turns_api_key_ts_index.down.sql":                            sessionTurnsAPIKeyTSIndex916Down,
	"startup/917_sanitize_block_reviews.sql":                                         sanitizeBlockReviews917,
	"startup/917_sanitize_block_reviews.down.sql":                                    sanitizeBlockReviews917Down,
	"startup/919_ursm_slot_daily_active_minutes.sql":                                 ursmSlotDailyActiveMinutes919,
	"startup/919_ursm_slot_daily_active_minutes.down.sql":                            ursmSlotDailyActiveMinutes919Down,
	"startup/920_node_probe_runs_cred_completed_idx.sql":                             nodeProbeRunsCredCompletedIdx920,
	"startup/920_node_probe_runs_cred_completed_idx.down.sql":                        nodeProbeRunsCredCompletedIdx920Down,
	"startup/921_sanitize_block_workbench.sql":                                       sanitizeBlockWorkbench921,
	"startup/921_sanitize_block_workbench.down.sql":                                  sanitizeBlockWorkbench921Down,
	"startup/922_model_credibility.sql":                                              modelCredibility922,
	"startup/922_model_credibility.down.sql":                                         modelCredibility922Down,
	"startup/923_schema_migrations_ledger_backfill.sql":                              schemaMigrationsLedgerBackfill923,
	"startup/923_schema_migrations_ledger_backfill.down.sql":                         schemaMigrationsLedgerBackfill923Down,
	"startup/924_credential_probe_queue_command_key_idx.sql":                         credentialProbeQueueCommandKeyIdx924,
	"startup/924_credential_probe_queue_command_key_idx.down.sql":                    credentialProbeQueueCommandKeyIdx924Down,
	// ★ 926（2026-10-30 输出合规审计轮）：补登记 —— 此前漏了本映射项，
	//   ⇒ setupSQLDir() 物化不出 926 ⇒ 安装器在 926 处 file not found。
	//   ★ 见上方 go:embed 处的 P0-1 说明（五点同步的第 2 点）。
	"startup/926_sanitize_block_review_degraded.sql":      sanitizeBlockReviewDegraded926,
	"startup/926_sanitize_block_review_degraded.down.sql": sanitizeBlockReviewDegraded926Down,
	// ★ 927（2026-10-31 12h 审计轮）：routing_policy 单例化（去重 + UNIQUE (tenant_id)）。
	"startup/927_routing_policy_singleton_unique.sql":  routingPolicySingletonUnique927,
	"startup/931_userscript_capture_family.sql":        userscriptCaptureFamily931,
	"startup/931_userscript_capture_family.down.sql":   userscriptCaptureFamily931Down,
	"startup/932_outbox_events_fresh_install.sql":      outboxEventsFreshInstall932,
	"startup/932_outbox_events_fresh_install.down.sql": outboxEventsFreshInstall932Down,
	"startup/933_task_events.sql":                      taskEvents933,
	"startup/933_task_events.down.sql":                 taskEvents933Down,
	// ★ 934–941（2026-11-04 运营管理与价格计费体系）。
	"startup/934_subscription_plan_commerce_columns.sql":       subscriptionPlanCommerceColumns934,
	"startup/934_subscription_plan_commerce_columns.down.sql":  subscriptionPlanCommerceColumns934Down,
	"startup/935_credit_ledger_owner_campaign_detail.sql":      creditLedgerOwnerCampaignDetail935,
	"startup/935_credit_ledger_owner_campaign_detail.down.sql": creditLedgerOwnerCampaignDetail935Down,
	"startup/936_subscription_plan_entitlements.sql":           subscriptionPlanEntitlements936,
	"startup/936_subscription_plan_entitlements.down.sql":      subscriptionPlanEntitlements936Down,
	"startup/937_promotion_campaigns.sql":                      promotionCampaigns937,
	"startup/937_promotion_campaigns.down.sql":                 promotionCampaigns937Down,
	"startup/938_tenant_budgets.sql":                           tenantBudgets938,
	"startup/938_tenant_budgets.down.sql":                      tenantBudgets938Down,
	"startup/939_tenant_model_rates.sql":                       tenantModelRates939,
	"startup/939_tenant_model_rates.down.sql":                  tenantModelRates939Down,
	"startup/940_market_price_reference_family.sql":            marketPriceReferenceFamily940,
	"startup/940_market_price_reference_family.down.sql":       marketPriceReferenceFamily940Down,
	"startup/941_supplier_view_market_columns.sql":             supplierViewMarketColumns941,
	"startup/941_supplier_view_market_columns.down.sql":        supplierViewMarketColumns941Down,
	// ★ 942–950（2026-11-05 报价系统 MVP W1 ＋ 2026-11-07 探测时间点规划轮）：embeddata 副本补映射接线。
	"startup/942_sales_supply_annotations.sql":                    salesSupplyAnnotations942,
	"startup/942_sales_supply_annotations.down.sql":               salesSupplyAnnotations942Down,
	"startup/943_sales_demand_cards.sql":                          salesDemandCards943,
	"startup/943_sales_demand_cards.down.sql":                     salesDemandCards943Down,
	"startup/944_sales_quotes.sql":                                salesQuotes944,
	"startup/944_sales_quotes.down.sql":                           salesQuotes944Down,
	"startup/945_sales_quote_versions.sql":                        salesQuoteVersions945,
	"startup/945_sales_quote_versions.down.sql":                   salesQuoteVersions945Down,
	"startup/946_sales_quote_items.sql":                           salesQuoteItems946,
	"startup/946_sales_quote_items.down.sql":                      salesQuoteItems946Down,
	"startup/947_sales_quote_approvals.sql":                       salesQuoteApprovals947,
	"startup/947_sales_quote_approvals.down.sql":                  salesQuoteApprovals947Down,
	"startup/948_sales_quote_shares.sql":                          salesQuoteShares948,
	"startup/948_sales_quote_shares.down.sql":                     salesQuoteShares948Down,
	"startup/949_supplier_view_binding_id.sql":                    supplierViewBindingId949,
	"startup/949_supplier_view_binding_id.down.sql":               supplierViewBindingId949Down,
	"startup/950_probe_queue_source_credential_recovery.sql":      probeQueueSourceCredentialRecovery950,
	"startup/950_probe_queue_source_credential_recovery.down.sql": probeQueueSourceCredentialRecovery950Down,
	"startup/927_routing_policy_singleton_unique.down.sql":        routingPolicySingletonUnique927Down,
	"startup/951_armor_judgments_created_at_idx.sql":              armorJudgmentsCreatedAtIdx951,
	"startup/951_armor_judgments_created_at_idx.down.sql":         armorJudgmentsCreatedAtIdx951Down,
	"startup/952_model_price_versions.sql":                        modelPriceVersions952,
	"startup/952_model_price_versions.down.sql":                   modelPriceVersions952Down,
	// ★ 958/959（2026-11-12 A-17 双币收口轮）：registry 表（958 六面补登记）+
	//   双地板地基（959）。
	"startup/958_market_platform_registry.sql":                             marketPlatformRegistry958,
	"startup/958_market_platform_registry.down.sql":                        marketPlatformRegistry958Down,
	"startup/959_market_dual_floor_a17.sql":                                marketDualFloorA17959,
	"startup/959_market_dual_floor_a17.down.sql":                           marketDualFloorA17959Down,
	"startup/960_migration_ledger_continuity_repair.sql":                   migrationLedgerContinuityRepair960,
	"startup/960_migration_ledger_continuity_repair.down.sql":              migrationLedgerContinuityRepair960Down,
	"startup/961_market_scoring_runs.sql":                                  marketScoringRuns961,
	"startup/961_market_scoring_runs.down.sql":                             marketScoringRuns961Down,
	"startup/962_recent_success_rate_index_aligned.sql":                    recentSuccessRateIndexAligned962,
	"startup/962_recent_success_rate_index_aligned.down.sql":               recentSuccessRateIndexAligned962Down,
	"startup/963_credential_total_requests_rollup.sql":                     credentialTotalRequestsRollup963,
	"startup/963_credential_total_requests_rollup.down.sql":                credentialTotalRequestsRollup963Down,
	"startup/953_models_canonical_featured.sql":                            modelsCanonicalFeatured953,
	"startup/953_models_canonical_featured.down.sql":                       modelsCanonicalFeatured953Down,
	"startup/954_probe_lane_trace_events.sql":                              probeLaneTraceEvents954,
	"startup/954_probe_lane_trace_events.down.sql":                         probeLaneTraceEvents954Down,
	"startup/964_promote_session_turns_default_retention_realign.sql":      promoteSessionTurnsDefaultRetentionRealign963,
	"startup/964_promote_session_turns_default_retention_realign.down.sql": promoteSessionTurnsDefaultRetentionRealign963Down,
	"startup/965_api_key_concurrency_minute.sql":                           apiKeyConcurrencyMinute965,
	"startup/965_api_key_concurrency_minute.down.sql":                      apiKeyConcurrencyMinute965Down,
	// ★ 966（2026-11-16 12h 审计轮补正）：此前只登记未投递 ⇒ 补 embeddata 副本
	// + //go:embed + 本映射三项，缺任一项 installer 都在 966 中断。
	"startup/966_auth_id_mapping_canonical_channel.sql":      authIDMappingCanonicalChannel966,
	"startup/966_auth_id_mapping_canonical_channel.down.sql": authIDMappingCanonicalChannel966Down,
	// ★ 967（2026-11-16 12h 审计轮补正）：prompt_injection_policies 三列。
	"startup/967_prompt_injection_llm_policy_columns.sql":      promptInjectionLLMPolicyColumns967,
	"startup/967_prompt_injection_llm_policy_columns.down.sql": promptInjectionLLMPolicyColumns967Down,
	// ★ 968（2026-11-16 12h 审计轮 0820）：plugin_config 表——原 DDL 在死通道
	// （顶层 migrations/）⇒ 永不建表 ⇒ 收编进正典通道。
	"startup/968_plugin_config.sql":      pluginConfig968,
	"startup/968_plugin_config.down.sql": pluginConfig968Down,
	// ★ 969（2026-11-16 12h 审计轮 0820）：approval_casdoor_mapping 表——
	// 原 DDL 在死通道（db/migrations/，README 冻结）⇒ 收编进正典通道。
	"startup/969_approval_casdoor_mapping.sql":          approvalCasdoorMapping969,
	"startup/969_approval_casdoor_mapping.down.sql":     approvalCasdoorMapping969Down,
	"startup/970_market_price_platform_quotes.sql":      marketPricePlatformQuotes970,
	"startup/970_market_price_platform_quotes.down.sql": marketPricePlatformQuotes970Down,
	// ★ 971（2026-11-17 同步并行车 + 部署验证轮）：pi_error_analysis_system——
	//   PI 检测错误队列 + LLM 分析结果（Phase 1 基础设施）。
	//   ★ 原件在 sql/migrations/domain/（死文件区，无执行器接线）⇒ 收编。
	"startup/971_pi_error_analysis_system.sql":      piErrorAnalysisSystem971,
	"startup/971_pi_error_analysis_system.down.sql": piErrorAnalysisSystem971Down,
	// ★ 972（2026-11-17 F3 残留地平线根修轮）：model_offers_update_trigger 补
	//   unavailable_recover_at（修经视图恢复写入留下恢复标记 ⇒ 残留地平线反弹的根因）
	//   + 一次性清存量残留行。
	"startup/972_model_offers_trigger_recover_at.sql":      modelOffersTriggerRecoverAt972,
	"startup/972_model_offers_trigger_recover_at.down.sql": modelOffersTriggerRecoverAt972Down,
	// ★ 2026-11-17 审计轮修正（并行列车漏登记）：974/975/976 的 map 条目。
	//   缺它们 ⇒ setupSQLDir 少这三个文件 ⇒ 部署通道静默少跑三个迁移。
	"startup/974_market_price_identity_and_tier.sql":          marketPriceIdentityAndTier974,
	"startup/974_market_price_identity_and_tier.down.sql":     marketPriceIdentityAndTier974Down,
	"startup/975_pricing_suggestion_audit.sql":                pricingSuggestionAudit975,
	"startup/975_pricing_suggestion_audit.down.sql":           pricingSuggestionAudit975Down,
	"startup/976_market_price_platform_quote_region.sql":      marketPricePlatformQuoteRegion976,
	"startup/976_market_price_platform_quote_region.down.sql": marketPricePlatformQuoteRegion976Down,
	// ★ 977（2026-11-17 PI 错误分析语义订正轮）：pi_error_analysis_semantics——
	//   971 的四语义订正（cleanup 时间口径 / 统计视图去膨胀 / queue_id 唯一 /
	//   L2 规则 pattern 分组）。
	"startup/977_pi_error_analysis_semantics.sql":      piErrorAnalysisSemantics977,
	"startup/977_pi_error_analysis_semantics.down.sql": piErrorAnalysisSemantics977Down,
	// ★ 978（2026-11-17 PI 规则集交付轮）：pi_canonical_rule_set——
	//   把 L1/L2 规则集纳入可投递通道（幂等补种 canonical 规则集）。
	"startup/978_pi_canonical_rule_set.sql":      piCanonicalRuleSet978,
	"startup/978_pi_canonical_rule_set.down.sql": piCanonicalRuleSet978Down,
	// ★ 979（2026-11-18 PI 分析管理面优化轮）：应用修复审计留痕列。
	"startup/979_pi_analysis_applied_actions.sql":      piAnalysisAppliedActions979,
	"startup/979_pi_analysis_applied_actions.down.sql": piAnalysisAppliedActions979Down,
	// ★ 980（2026-11-19 PI 统计一致性批判审计轮）：视图口径对齐。
	"startup/980_pi_analysis_stats_view_alignment.sql":      piAnalysisStatsViewAlignment980,
	"startup/980_pi_analysis_stats_view_alignment.down.sql": piAnalysisStatsViewAlignment980Down,
	// ★ 981（2026-11-19 会话分析系统基础轮）：元数据列 + 物化视图。
	"startup/981_session_analytics_foundation.sql":      sessionAnalyticsFoundation981,
	"startup/981_session_analytics_foundation.down.sql": sessionAnalyticsFoundation981Down,
	// ★★★ 2026-11-24 合并轮二十·teams 族退役：★ 我方 918→1000→**1000-1003**
	//   那条线整体退役、★ **改用上游 055/056/057/058**（★ 上游三通道已完整登记、
	//   ★ **生产 211 已 applied**、★ 对象集合与我方版**逐件完全一致**、★ 且
	//   ★ 055-058 是**三位数** ⇒ 不违反 `^[0-9]{3}_` 硬约束）★★
	//   ｜★★ **★ 为什么必须退役（三条硬证据）★★**：★★ ① 我方 1000-1003 是
	//   ★ **四位数** ⇒ `migrationNumPrefix=^[0-9]{3}_` 对它**完全隐形** ⇒ ★
	//   ★ **它根本不会被任何通道投递**（★ 仓内 sqlguard 早有同款注记）★★；
	//   ★ ② 上游 055-058 **生产已 applied** ⇒ ★ 改它的字节＝**L23 字节冻结分叉**
	//   ★ ⇒ ★ 加固版（锁预算 + 事务包裹 + public. 限定）**无法落到生产** ★★；
	//   ★ ③ 两套并存 ⇒ 台账与 census expect 双份归属 ⇒ 门必红 ★★
	//   ⇒ ★★ **⇒ 结论：采纳上游 055-058、★ 我方那条线整体退役** ★★
	// ★ 918/925/973/986（2026-11-23 团队功能底座轮，★ 原 055-058 ⇒ 曾用 982-985
	// ⇒ 撞上游 982_provider_call_attempts 后避让）：teams 四件套。
	// ★ 990/991（2026-11-19 stats 统计口径轮）：统计一致性修复 + 时区标准化。
	"startup/990_stats_consistency_fixes.sql":        statsConsistencyFixes990,
	"startup/991_stats_timezone_standardization.sql": statsTimezoneStandardization991,
	"startup/992_add_cst_timezone_functions.sql":     cstTimezoneFunctions992,
	// ★ 993（2026-11-21 审计轮补齐）：report_snapshots_exact_cost_cents。
	"startup/993_report_snapshots_exact_cost_cents.sql":      reportSnapshotsExactCostCents993,
	"startup/993_report_snapshots_exact_cost_cents.down.sql": reportSnapshotsExactCostCents993Down,
	// ★ 994（2026-11-20 会话分析闭环审计轮）：owner 键统一双源 + 视图族重建 + 关闭路径补列。
	"startup/994_session_analytics_owner_key_and_close_path.sql":      sessionAnalyticsOwnerKey994,
	"startup/994_session_analytics_owner_key_and_close_path.down.sql": sessionAnalyticsOwnerKey994Down,
	// ★ 995（2026-11-20 错误处理手册轮）：error_playbook 两表 + 种子条目。
	"startup/995_error_playbook.sql":      errorPlaybook995,
	"startup/995_error_playbook.down.sql": errorPlaybook995Down,
	// ★ 996（2026-11-21 青岛联通方案 W1-Q1）：tenant_budgets enforcement_mode。
	"startup/996_tenant_budget_enforcement_mode.sql":          tenantBudgetEnforcementMode996,
	"startup/996_tenant_budget_enforcement_mode.down.sql":     tenantBudgetEnforcementMode996Down,
	"startup/997_tasks_dimension_table.sql":                   tasksDimensionTable997,
	"startup/997_tasks_dimension_table.down.sql":              tasksDimensionTable997Down,
	"startup/998_session_summaries_task_association.sql":      sessionSummariesTaskAssociation998,
	"startup/998_session_summaries_task_association.down.sql": sessionSummariesTaskAssociation998Down,
	"startup/999_session_summary_layers.sql":                  sessionSummaryLayers999,
	"startup/999_session_summary_layers.down.sql":             sessionSummaryLayers999Down,
	// ★ 999a（2026-11-24 数据维护手册轮；★ 编号取字母后缀空号：sqlguard migrationNumPrefix 钉死 ^[0-9]{3}_ ⇒ 四位数对守卫隐形；983b/983c 先例）：运维/数据维护手册条目六条。
	"startup/973_request_metrics_projection.sql":      requestMetricsProjection973,
	"startup/973_request_metrics_projection.down.sql": requestMetricsProjection973Down,
	"startup/999a_data_maintenance_playbook.sql":      dataMaintenancePlaybook999a,
	"startup/999a_data_maintenance_playbook.down.sql": dataMaintenancePlaybook999aDown,
	// ★ 999b/999c/999d（2026-11-26 存量缺口收口轮 · 第 31 轮）：★ 三条都是
	// 「让生产 SQL 已经引用的列真的有投递来源」—— 来源是第 30 轮新立的
	// 「生产 SQL 引用的表与列必须有投递来源创建」门第一次校准时抓出的存量缺口。
	"startup/999b_system_probe_run_tokens.sql":       systemProbeRunTokens999b,
	"startup/999b_system_probe_run_tokens.down.sql":  systemProbeRunTokens999bDown,
	"startup/999c_tool_usage_stats_columns.sql":      toolUsageStatsColumns999c,
	"startup/999c_tool_usage_stats_columns.down.sql": toolUsageStatsColumns999cDown,
	"startup/999d_tenant_ops_scope.sql":              tenantOpsScope999d,
	"startup/999d_tenant_ops_scope.down.sql":         tenantOpsScope999dDown,
	// ★ 999e（2026-12-01 W4.3 渠道商门户投递收口轮）：resellers 表
	//   —— admin/reseller_handler.go 的 CRUD 引用它；五点同步的第 ③ 点
	//   （go:embed 变量 ＋ 本 map 的两条条目）。
	"startup/999e_resellers_table.sql":                            resellersTable999e,
	"startup/999e_resellers_table.down.sql":                       resellersTable999eDown,
	"startup/633_tenant_attachment_quotas.sql":                    tenantAttachmentQuotas633,
	"startup/633_tenant_attachment_quotas.down.sql":               tenantAttachmentQuotas633Down,
	"startup/1000_billing_status_and_credit_limit.sql":            billingStatusCreditLimit1000,
	"startup/1000_billing_status_and_credit_limit.down.sql":       billingStatusCreditLimit1000Down,
	"startup/1001_bill_payment_tracking.sql":                      billPaymentTracking1001,
	"startup/1001_bill_payment_tracking.down.sql":                 billPaymentTracking1001Down,
	"startup/1002_billing_retry_queue.sql":                        billingRetryQueue1002,
	"startup/1002_billing_retry_queue.down.sql":                   billingRetryQueue1002Down,
	"startup/1003_org_hierarchy_and_wallets.sql":                  orgHierarchyWallets1003,
	"startup/1003_org_hierarchy_and_wallets.down.sql":             orgHierarchyWallets1003Down,
	"startup/1004_three_tier_model_policies.sql":                  threeTierModelPolicies1004,
	"startup/1004_three_tier_model_policies.down.sql":             threeTierModelPolicies1004Down,
	"startup/1005_user_roles_array.sql":                           userRolesArray1005,
	"startup/1005_user_roles_array.down.sql":                      userRolesArray1005Down,
	"startup/1006_drop_orphan_v1_promote_function.sql":            dropOrphanV1PromoteFunction1006,
	"startup/1006_drop_orphan_v1_promote_function.down.sql":       dropOrphanV1PromoteFunction1006Down,
	"startup/1007_credential_capabilities_multiprotocol.sql":      credentialCapabilitiesMultiprotocol1007,
	"startup/1007_credential_capabilities_multiprotocol.down.sql": credentialCapabilitiesMultiprotocol1007Down,
	"startup/1008_billing_system_tables.sql":                      billingSystemTables1008,
	"startup/1008_billing_system_tables.down.sql":                 billingSystemTables1008Down,
	// ★ 2026-12-01 L253 轮补上游 1009 的五点同步缺的两点（★ 上游 7e4faa4807 只做了四点 ★）：
	//   ① canonical 有、② embeddata 副本本轮补、③ go:embed 变量 ＋ 本 map 条目本轮补、
	//   ④ StartupFiles 上游已做、⑤ 清单上游已做、⑥ 通道腿本轮补。
	"startup/1009_vapeur_claude_stream_unblock.sql":      vapeurClaudeStreamUnblock1009,
	"startup/1009_vapeur_claude_stream_unblock.down.sql": vapeurClaudeStreamUnblock1009Down,
	// ★ 2026-12-01 迁移 1010：vapeur gemini 协议支持
	//   为 vapeur adaptive_allowed 添加 gemini-generate，修复 gemini 模型协议适配
	"startup/1010_vapeur_gemini_protocol.sql":      vapeurGeminiProtocol1010,
	"startup/1010_vapeur_gemini_protocol.down.sql": vapeurGeminiProtocol1010Down,
	// ★ 1012（L309 轮改号 · 组织层级预留件）：无 down 件（沿 canonical 现状）。
	"startup/1012_org_hierarchy_support.sql": orgHierarchySupport1012,
	// ★ 1011（L309 轮补安装器腿）：Casdoor 组织映射表。
	"startup/1011_casdoor_org_mapping.sql":      casdoorOrgMapping1011,
	"startup/1011_casdoor_org_mapping.down.sql": casdoorOrgMapping1011Down,
	// ★ 1013（会话标题投递轮 · 本轮代上游补安装器腿）：sessions 标题四列（有 down 件）。
	"startup/1013_session_title_fields.sql":      sessionTitleFields1013,
	"startup/1013_session_title_fields.down.sql": sessionTitleFields1013Down,
	// ★ 1014（Casdoor 参数可配置化轮）：plugin_config.casdoor_config JSONB（有 down 件）。
	"startup/1014_plugin_config_casdoor_params.sql":             pluginConfigCasdoorParams1014,
	"startup/1014_plugin_config_casdoor_params.down.sql":        pluginConfigCasdoorParams1014Down,
	"startup/1015_subscription_plans_commerce_columns.sql":      subscriptionPlansCommerceColumns1015,
	"startup/1015_subscription_plans_commerce_columns.down.sql": subscriptionPlansCommerceColumns1015Down,
	// ★ 1016（L445 批判式审计轮 · G4 半开兜底 F1 根因）：视图 unavailable_reason
	//   CASE 顺序修正（周期配额先于 suspended 判定）；无 down 件。
	"startup/1016_v_routable_credential_models_quota_reason_priority.sql": routableCredentialModelsQuotaReason1016,
	// ★ 1017（余额归一化路由与访问套餐轮）：credentials 四列 ＋ 访问套餐四表（有 down 件）。
	"startup/1017_balance_routing_and_access_packages.sql":      balanceRoutingAndAccessPackages1017,
	"startup/1017_balance_routing_and_access_packages.down.sql": balanceRoutingAndAccessPackages1017Down,
	// ★ 1018（2026-12-23 管理台三级额度与用量轮）：period_quota_policies 表（有 down 件）。
	"startup/1018_period_quota_policies.sql":      periodQuotaPolicies1018,
	"startup/1018_period_quota_policies.down.sql": periodQuotaPolicies1018Down,
	// ★ 1019（2026-12-25 T-05 / S-W4 P0）：models_canonical.residency 标签（有 down 件）。
	"startup/1019_model_residency.sql":      modelResidency1019,
	"startup/1019_model_residency.down.sql": modelResidency1019Down,
	// ★ 1018 的 map 条目已在上方（1017 之后、1019 之前）唯一登记 ⇒
	//   合并期两侧并取产生的第二份重复条目在此删除（duplicate key 编译错）。
	"startup/1021_scoped_mcp.sql":                     scopedMCP1021,
	"startup/1021_scoped_mcp.down.sql":                scopedMCP1021Down,
	"startup/1022_period_quota_reservations.sql":      periodQuotaReservations1022,
	"startup/1022_period_quota_reservations.down.sql": periodQuotaReservations1022Down,
	// ★ 1023（2026-12-29）：凭据复合限流模式 rpm_and_concurrent 的 DB 约束，
	//   并移除 479/db.go 的四值旧约束 credentials_concurrency_mode_check。
	"startup/1023_credentials_rpm_and_concurrent_mode.sql":      credentialsRpmAndConcurrent1023,
	"startup/1023_credentials_rpm_and_concurrent_mode.down.sql": credentialsRpmAndConcurrent1023Down,
	// ★ 1004A/1004B（L309 轮补投递腿）：默认组织支持 + 强制组织归属（无 down 件）。
	"startup/1004A_default_org_support.sql":  defaultOrgSupport1004A,
	"startup/1004B_enforce_org_not_null.sql": enforceOrgNotNull1004B,
	// ★ 999e 的两条 map 条目在 2973 行区（999d 之后、按迁移号排序）——
	//   此处那两条重复条目已删（duplicate key 编译错，L309 轮去重）。
	// ★ 2026-11-28 42P01 根残留清理轮代上游收口：1357e62917（W4.3 渠道商车道轮）
	//   为 492 加了 go:embed 变量与 StartupFiles 条目，但漏了本 map 条目
	//   （五点同步的第 2 点半缺）⇒ setupSQLDir 物化不出 492 ⇒
	//   TestStartupFilesAreAllEmbedded 红（974/975/976 同型先例）。
	"startup/492_channels_customers.sql":      channelsCustomers492,
	"startup/492_channels_customers.down.sql": channelsCustomers492Down,
	"startup/983_request_metrics.sql":         requestMetrics983,
	"startup/983_request_metrics.down.sql":    requestMetrics983Down,
	// ★ 983b（2026-11-24 12h 修订审计轮）：request_metrics 补记原始模型名列。
	//   ★ 983 的补列件（主号+字母后缀）⇒ 必须排在 983 建表件之后。
	"startup/983b_add_raw_model_name.sql":      addRawModelName983b,
	"startup/983b_add_raw_model_name.down.sql": addRawModelName983bDown,
	// ★ 983c（2026-11-24 12h 修订审计轮第二轮）：request_metrics 补复合游标索引。
	"startup/983c_add_occurred_cursor_index.sql":          addOccurredCursorIndex983c,
	"startup/983c_add_occurred_cursor_index.down.sql":     addOccurredCursorIndex983cDown,
	"startup/983j_request_metrics_973_repair.sql":         requestMetricsRepair983j,
	"startup/983j_request_metrics_973_repair.down.sql":    requestMetricsRepair983jDown,
	"startup/983k_request_metrics_daily_summary.sql":      requestMetricsDailySummary983k,
	"startup/983k_request_metrics_daily_summary.down.sql": requestMetricsDailySummary983kDown,
	"startup/983l_request_metrics_daily_board.sql":        requestMetricsDailyBoard983l,
	"startup/983l_request_metrics_daily_board.down.sql":   requestMetricsDailyBoard983lDown,
	"startup/983m_request_metrics_daily_history.sql":      requestMetricsDailyHistory983m,
	"startup/983m_request_metrics_daily_history.down.sql": requestMetricsDailyHistory983mDown,

	"startup/983n_request_metrics_daily_tenant_history.sql":          requestMetricsDailyTenantHistory983n,
	"startup/983n_request_metrics_daily_tenant_history.down.sql":     requestMetricsDailyTenantHistory983nDown,
	"startup/983o_request_metrics_daily_history_details.sql":         requestMetricsDailyHistoryDetails983o,
	"startup/983o_request_metrics_daily_history_details.down.sql":    requestMetricsDailyHistoryDetails983oDown,
	"startup/983p_request_metrics_history_pages.sql":                 requestMetricsHistoryPages983p,
	"startup/983p_request_metrics_history_pages.down.sql":            requestMetricsHistoryPages983pDown,
	"startup/983q_request_metrics_board_hours.sql":                   requestMetricsBoardHours983q,
	"startup/983q_request_metrics_board_hours.down.sql":              requestMetricsBoardHours983qDown,
	"startup/983r_request_metrics_board_hour_distributions.sql":      requestMetricsBoardHourDistributions983r,
	"startup/983r_request_metrics_board_hour_distributions.down.sql": requestMetricsBoardHourDistributions983rDown,
	// ★ 055-058（2026-11-23 团队层级预算基础设施 W2-Q2）：团队族四表。
	//   ★ 原先只建了 canonical + embeddata 双副本、没进任何通道
	//   ⇒ 团队族四表从来没被任何通道建过 ⇒ 本轮补齐接线。
	"startup/055_teams_table.sql":           teamsTable055,
	"startup/055_teams_table.down.sql":      teamsTable055Down,
	"startup/056_user_teams.sql":            userTeams056,
	"startup/056_user_teams.down.sql":       userTeams056Down,
	"startup/057_api_keys_team_id.sql":      apiKeysTeamID057,
	"startup/057_api_keys_team_id.down.sql": apiKeysTeamID057Down,
	"startup/058_team_budgets.sql":          teamBudgets058,
	"startup/058_team_budgets.down.sql":     teamBudgets058Down,
	// ★ 984（2026-11-24 P1 会话宇宙探测误杀修复轮）：会话宇宙谓词加「真实计费豁免」。
	"startup/984_session_universe_cost_aware_probe_scope.sql":      sessionUniverseCostAwareProbeScope984,
	"startup/984_session_universe_cost_aware_probe_scope.down.sql": sessionUniverseCostAwareProbeScope984Down,
	// ★ 989（2026-11-23 L20 修红轮）：会话分析族记账连续性修复（981 自登记回填）。
	"startup/989_migration_ledger_session_analytics_981_repair.sql":      migrationLedgerSessionAnalytics981Repair989,
	"startup/989_migration_ledger_session_analytics_981_repair.down.sql": migrationLedgerSessionAnalytics981Repair989Down,
	"startup/982_provider_call_attempts.sql":                             providerCallAttempts982,
	"startup/982_provider_call_attempts.down.sql":                        providerCallAttempts982Down,
	// ★ 1000（2026-11-23 合并轮九 · 代上游补接线）：★ 上游 `b8f2935f4` 的统计专用分区表。
	// ★★ 2026-11-24 合并轮十：★ 上游把该迁移【重编号】为 `983_request_metrics`
	//   （★ 见 §9.30 ㉒-2）⇒ ★ 1000 的两件拷贝已随之删除 ⇒ ★★ **本映射表的
	//   1000 两行必须在同一次改动里删掉** ⇒ ★ 否则 `//go:embed` 会指向
	//   **不存在的文件** ⇒ ★★ **整个 installer 主包编译失败**（★ 上游重编号
	//   那笔自己就漏了这两行 ⇒ ★ `origin/main` 上当场编译不过 ★★）。
	// ★ ⇒ ★ 现只保留 983 的两行（★ 983 的 embed 声明见上）。
	// ★★★ 2026-11-24 合并轮二十·teams 族三避：★ ★★ **本段注释里说的
	//   「1000」现在指的是【旧的 1000_request_metrics 那一族】、★ 而 teams
	//   四件套已三避为 **1000/1001/1002/1003**（★ 见上方 embed 声明段）★★
	//   ⇒ ★ **两者不再是同一件东西**、★ 编号撞车已由三避解掉 ★★
	//   ｜★★ **上游本批新增的 985/986/987/988/925 五组映射全部保留**（★ 上游
	//   ★ 自己新推的迁移、★ 我方一行未删）★★
	"startup/987_provider_invoice_evidence.sql":           providerInvoiceEvidence987,
	"startup/987_provider_invoice_evidence.down.sql":      providerInvoiceEvidence987Down,
	"startup/985_request_reconciliation_links.sql":        requestReconciliationLinks985,
	"startup/985_request_reconciliation_links.down.sql":   requestReconciliationLinks985Down,
	"startup/986_provider_attempt_media_usage.sql":        providerAttemptMediaUsage986,
	"startup/986_provider_attempt_media_usage.down.sql":   providerAttemptMediaUsage986Down,
	"startup/988_provider_invoice_usage_buckets.sql":      providerInvoiceUsageBuckets988,
	"startup/988_provider_invoice_usage_buckets.down.sql": providerInvoiceUsageBuckets988Down,
	"startup/925_supplier_contract_rates.sql":             supplierContractRates925,
	"startup/925_supplier_contract_rates.down.sql":        supplierContractRates925Down,

	// ★ 955（2026-11-09 模型指纹验证增强轮）：被动式模型指纹基线表。
	"startup/955_passive_model_fingerprints.sql":      passiveModelFingerprints955,
	"startup/955_passive_model_fingerprints.down.sql": passiveModelFingerprints955Down,
	// ★ 956（2026-11-10 上游恢复检测及时性轮）：minimax-m3.1-flash 标 featured。
	"startup/956_minimax_m31_flash_featured.sql":      minimaxM31FlashFeatured956,
	"startup/956_minimax_m31_flash_featured.down.sql": minimaxM31FlashFeatured956Down,
	// ★ 957（2026-11-11 闭集门第三次复发轮）：self_check_runs.error_type 的
	//   CHECK 闭集补 `rate_limit_observed`（errorsx 新 kind 的镜像面）。
	"startup/957_self_check_error_type_kind_closure_rate_limit_observed.sql":      selfCheckErrorTypeKindClosureRateLimitObserved957,
	"startup/957_self_check_error_type_kind_closure_rate_limit_observed.down.sql": selfCheckErrorTypeKindClosureRateLimitObserved957Down,
	// ★ 928（2026-11-02）：探测流量物理隔离车道（session_turns_probe_hot + request_stats_probe_minute）。
	"startup/928_probe_traffic_physical_lane.sql":      probeTrafficPhysicalLane928,
	"startup/928_probe_traffic_physical_lane.down.sql": probeTrafficPhysicalLane928Down,
	// ★ 929（2026-11-02 12h 审计轮 P1）：self_check_runs.error_type CHECK 闭集补齐
	//   （errorsx.ErrorKind 闭集 32 kind + 5 个 worker 专用字面量）。
	"startup/929_self_check_error_type_kind_closure.sql":                        selfCheckErrorTypeKindClosure929,
	"startup/929_self_check_error_type_kind_closure.down.sql":                   selfCheckErrorTypeKindClosure929Down,
	"startup/930_self_check_error_type_kind_closure_model_unavailable.sql":      selfCheckErrorTypeKindClosureModelUnavailable930,
	"startup/930_self_check_error_type_kind_closure_model_unavailable.down.sql": selfCheckErrorTypeKindClosureModelUnavailable930Down,
	"startup/915_recent_cache_hit_rate.sql":                                     recentCacheHitRate915,
	"startup/915_recent_cache_hit_rate.down.sql":                                recentCacheHitRate915Down,
	"startup/859_tighten_pii_phone_intl_regex.sql":                              tightenPiiPhoneIntlRegex859,
	"startup/852_models_canonical_column_set_reconcile.sql":                     modelsCanonicalColumnSetReconcile852,
	"startup/489_credential_probe_queue_startup_backfill.sql":                   credentialProbeQueueStartupBackfill489,
	"startup/490_credential_probe_queue_runtime_columns.sql":                    credentialProbeQueueRuntimeColumns490,
	"startup/853_credential_probe_queue_automatic.sql":                          credentialProbeQueueAutomatic853,
	"startup/854_session_turns_advisory_lock_key.sql":                           sessionTurnsAdvisoryLockKey854,
	"startup/855_session_analytics_time_window.sql":                             sessionAnalyticsTimeWindow855,
	"startup/857_analyze_columnar_staleness_gate.sql":                           analyzeColumnarStalenessGate857,
	"startup/858_request_logs_final_success_gsid_idx.sql":                       requestLogsFinalSuccessGsidIdx858,
	"startup/829_bodies_columnar_rollback.sql":                                  bodiesColumnarRollback829,
	"startup/835_modality_verify_probe_ledger.sql":                              modalityVerifyProbeLedger835,
	"startup/834_supplier_errors_base_tables.sql":                               supplierErrorsBaseTables834,
	"startup/836_supplier_errors_heap_reassert.sql":                             supplierErrorsHeapReassert836,
}

// 临时存放 embed SQL 的目录（运行时写入）

// ── Cobra 入口 ──────────────────────────────────────────────────

func main() {
	root := &cobra.Command{
		Use:   "llm-gw-installer",
		Short: "llm-gateway-go 跨平台一键安装器",
		Long: fmt.Sprintf(`llm-gw-installer v%s

为客户机器提供零依赖、跨平台的一键部署体验。
支持 Windows / Linux / macOS / 国产 OS / 国产 CPU。
内置 4 层镜像源兜底（离线包 → 内部 registry → 国内 mirror → 官方源）。`,
			installerVersion),
	}

	root.AddCommand(doctorCmd())
	root.AddCommand(installCmd())
	root.AddCommand(uninstallCmd())
	root.AddCommand(versionCmd())
	root.AddCommand(activateCmd())
	root.AddCommand(heartbeatCmd())
	root.AddCommand(upgradeCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
}

// ── activate 子命令 ─────────────────────────────────────────────

func activateCmd() *cobra.Command {
	var (
		mode        string
		email       string
		licenseKey  string
		licensePath string
		masterURL   string
		agree       bool
	)

	cmd := &cobra.Command{
		Use:   "activate",
		Short: "License 激活管理",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runActivate(mode, email, licenseKey, licensePath, masterURL, agree)
		},
	}

	cmd.Flags().StringVar(&mode, "mode", "", "激活模式: trial | key | offline-request | offline-import")
	cmd.Flags().StringVar(&email, "email", "", "邮箱地址（trial 模式）")
	cmd.Flags().StringVar(&licenseKey, "license-key", "", "License Key（key / offline-request 模式）")
	cmd.Flags().StringVar(&licensePath, "license-path", "license.dat", "离线 license 文件路径（offline-import 模式）")
	cmd.Flags().StringVar(&masterURL, "master-url", "https://llm.kxpms.cn", "主控端 URL")
	cmd.Flags().BoolVar(&agree, "agree", false, "同意服务条款和隐私政策（trial 模式必填）")

	return cmd
}

// ── doctor 子命令 ──────────────────────────────────────────────

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "检测当前环境",
		RunE:  runDoctor,
	}
}

func runDoctor(cmd *cobra.Command, args []string) error {
	printBanner()

	fmt.Println("▶ 环境检测 ...")

	osInfo, err := envdetect.Detect()
	if err != nil {
		return fmt.Errorf("检测 OS 失败: %w", err)
	}

	fmt.Printf("  ✅ OS:        %s (%s)\n", osInfo.Distribution, osInfo.Arch)
	fmt.Printf("  ✅ 内核:      %s\n", osInfo.Kernel)
	fmt.Printf("  ✅ 包管理器:  %s\n", osInfo.PackageMgr)
	if osInfo.IsChineseOS() {
		fmt.Printf("  ℹ️  国产 OS:  是\n")
	}
	fmt.Printf("  ✅ 容器引擎:  %s %s\n", osInfo.ContainerEng, osInfo.DockerVersion)
	fmt.Printf("  ✅ sudo:      %v\n", osInfo.HasSudo)

	fmt.Println("\n▶ 网络探测 ...")
	net := envdetect.ProbeNetwork()
	fmt.Printf("  %s registry.kxpms.cn\n", boolMark(net.InternalRegistryOK))
	fmt.Printf("  %s aliyun mirror\n", boolMark(net.AliyunMirrorOK))
	fmt.Printf("  %s docker.io\n", boolMark(net.DockerHubOK))

	fmt.Println("\n▶ 前置条件 ...")
	prereq, _ := envdetect.CheckPrereq([]int{8781, 5432, 6379})
	fmt.Printf("  %s 端口空闲: %v\n", boolMark(prereq.PortsOK), prereq.PortsInUse)
	if !prereq.PortsOK {
		for _, port := range prereq.PortsInUse {
			if proc, ok := prereq.PortDetails[port]; ok {
				fmt.Printf("     端口 %d: %s\n", port, proc)
			}
		}
	}
	fmt.Printf("  ✅ 磁盘:     %d GB\n", prereq.DiskFreeGB)
	fmt.Printf("  ✅ 内存:     %d MB\n", prereq.RAMMB)

	return nil
}

// ── install 子命令 ─────────────────────────────────────────────

func installCmd() *cobra.Command {
	var (
		skipDoctor     bool
		skipPrompt     bool
		installDir     string
		configFile     string
		modeFlag       string
		masterURLFlag  string
		skipActivation bool
		freshConfig    bool
	)

	cmd := &cobra.Command{
		Use:   "install",
		Short: "一键安装并部署 llm-gateway-go",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInstall(installOpts{
				SkipDoctor:     skipDoctor,
				SkipPrompt:     skipPrompt,
				InstallDir:     installDir,
				ConfigFile:     configFile,
				Mode:           modeFlag,
				MasterURL:      masterURLFlag,
				SkipActivation: skipActivation,
				FreshConfig:    freshConfig,
			})
		},
	}

	cmd.Flags().BoolVar(&skipDoctor, "skip-doctor", false, "跳过环境检测")
	cmd.Flags().BoolVar(&skipPrompt, "skip-prompt", false, "跳过交互（需提供 --config）")
	cmd.Flags().StringVar(&installDir, "dir", "", "安装目录（默认当前目录）")
	cmd.Flags().StringVar(&configFile, "config", "", "配置文件路径（跳过交互）")
	cmd.Flags().StringVar(&modeFlag, "mode", "", "存储模式: full | lite（空 = 走交互或默认 full）")
	cmd.Flags().StringVar(&masterURLFlag, "master-url", "https://llm.kxpms.cn", "主控端 URL（license 激活/心跳）")
	cmd.Flags().BoolVar(&skipActivation, "skip-activation", false, "跳过 install 末尾的自动激活调用（激活逻辑由后续子代理 B 接管）")
	cmd.Flags().BoolVar(&freshConfig, "fresh-config", false, "放弃既有 .env 重新生成全部配置/密钥（默认检测到已有安装时复用原配置）")

	return cmd
}

type installOpts struct {
	SkipDoctor     bool
	SkipPrompt     bool
	InstallDir     string
	ConfigFile     string
	Mode           string // "" / "full" / "lite"（空 = 由 wizard 或 config 决定）
	MasterURL      string // 默认 https://llm.kxpms.cn
	SkipActivation bool
	FreshConfig    bool // true = 检测到已有 .env 也重新生成（全新安装语义）
}

func runInstall(opts installOpts) error {
	printBanner()

	var osInfo *envdetect.OSInfo
	var err error

	// 1. 环境检测（--skip-doctor 可跳过）
	if opts.SkipDoctor {
		logStep("1/9", "环境检测（已跳过）")
		osInfo, err = envdetect.Detect()
		if err != nil {
			return fmt.Errorf("基础环境检测失败: %w", err)
		}
		goto prereqCheck
	}

	logStep("1/9", "环境检测")
	osInfo, err = envdetect.Detect()
	if err != nil {
		return fmt.Errorf("环境检测失败: %w", err)
	}
	fmt.Printf("  ✅ %s (%s) | %s | %s\n",
		osInfo.Distribution, osInfo.Arch, osInfo.PackageMgr, osInfo.ContainerEng)
	if osInfo.ContainerEng == envdetect.EngNone {
		logInfo("  ⚠️  Docker 未安装，尝试自动安装 ...")
		strategy := envdetect.PlanInstall(osInfo, true)
		if err := strategy.Execute(osInfo, logInfo); err != nil {
			return fmt.Errorf("Docker 安装失败: %w", err)
		}
		// 重新探测：必须成功，否则报错（吞错会导致后续步骤 100% 失败）
		newInfo, err := envdetect.Detect()
		if err != nil {
			return fmt.Errorf("Docker 安装后重新探测失败: %w", err)
		}
		if newInfo == nil || newInfo.ContainerEng == envdetect.EngNone {
			return fmt.Errorf("Docker 安装后仍检测不到容器引擎，请手动验证后重跑")
		}
		osInfo.ContainerEng = newInfo.ContainerEng
		osInfo.DockerVersion = newInfo.DockerVersion
	}

	// 2. 前置条件
prereqCheck:
	prereq, _ := envdetect.CheckPrereq([]int{8781, 5432, 6379})
	if !prereq.PortsOK {
		msg := fmt.Sprintf("端口被占用: %v（可能需要修改配置）", prereq.PortsInUse)
		for _, port := range prereq.PortsInUse {
			if proc, ok := prereq.PortDetails[port]; ok {
				msg += fmt.Sprintf("\n  端口 %d: %s", port, proc)
			}
		}
		logWarn(msg)
	}
	if prereq.DiskFreeGB < 5 {
		return fmt.Errorf("磁盘空间不足: %d GB (需要至少 5 GB)", prereq.DiskFreeGB)
	}

	// 3. 准备安装目录
	installDir := opts.InstallDir
	if installDir == "" {
		installDir, _ = os.Getwd()
	}
	if err := os.Chdir(installDir); err != nil {
		return fmt.Errorf("切换到安装目录失败: %w", err)
	}

	// 4. 配置：交互向导 或 从文件加载（--config）/ 自动生成（--skip-prompt）
	logStep("2/9", "配置")
	imageTag := readAppImageTag()
	var cfg *prompt.InstallConfig
	// 2-pre. 已有安装检测：install 不是 update —— 安装目录里已有 .env
	// （既往安装写下的密钥/配置）时，默认把它作为配置基底，缺什么补什么。
	// 不复用会导致 POSTGRES/API/JWT/加密密钥全部重新生成；加密密钥一旦轮换，
	// 既有凭据密文不可解 —— 这是「更新」场景里最坏的静默破坏。
	// 显式 --fresh-config 放弃旧配置（全新安装语义）。
	reuseEnv := ""
	if opts.ConfigFile == "" && !opts.FreshConfig {
		if _, statErr := os.Stat(filepath.Join(installDir, ".env")); statErr == nil {
			reuseEnv = filepath.Join(installDir, ".env")
		}
	}
	if reuseEnv != "" {
		logWarn("  ⚠️  检测到已有安装（" + reuseEnv + " 存在）")
		logInfo("  ▶ 复用既有配置（更新语义：保留原配置与密钥，缺失项自动补齐；全新安装请先 uninstall 或加 --fresh-config）")
	}
	if opts.ConfigFile != "" {
		// 从配置文件加载（CI 自动化场景）
		logInfo(fmt.Sprintf("  ▶ 从 %s 加载配置 ...", opts.ConfigFile))
		cfg, err = prompt.LoadFromEnvFile(opts.ConfigFile, imageTag, installDir)
		if err != nil {
			return fmt.Errorf("加载配置失败: %w", err)
		}
		logInfo("  ✅ 配置已加载（缺失的 secrets 已自动生成）")
	} else if reuseEnv != "" {
		// 已有安装：以既有 .env 为基底（等价隐式 --config）。
		cfg, err = prompt.LoadFromEnvFile(reuseEnv, imageTag, installDir)
		if err != nil {
			return fmt.Errorf("加载既有配置失败: %w", err)
		}
		logInfo("  ✅ 既有配置已加载（缺失的 secrets 已自动生成）")
	} else if opts.SkipPrompt {
		// 跳过交互：全部用默认值 + 自动生成 secrets
		logInfo("  ▶ --skip-prompt 模式：使用默认配置 + 自动生成 secrets")
		cfg, err = prompt.LoadFromEnvFile("", imageTag, installDir)
		if err != nil {
			return fmt.Errorf("生成默认配置失败: %w", err)
		}
		logInfo("  ✅ 默认配置已生成")
	} else {
		// 交互向导
		wiz := prompt.NewWizard(imageTag)
		cfg, err = wiz.Run(installDir)
		if err != nil {
			return fmt.Errorf("配置失败: %w", err)
		}
	}
	cfg.InstallPath = installDir

	// 2a. CLI flag 覆盖（--mode / --master-url / --skip-activation 优先级最高）
	// 镜像 tag 是「版本物」不是「用户配置」：复用已有 .env 时 APP_IMAGE_TAG
	// 可能停留在旧版本 —— 环境变量显式给出的新 tag（readAppImageTag 的第一
	// 优先源）必须覆盖它，否则「更新」会重新拉回旧镜像。
	if envTag := os.Getenv("APP_IMAGE_TAG"); envTag != "" && cfg.AppImageTag != envTag {
		logInfo(fmt.Sprintf("  ▶ APP_IMAGE_TAG 环境变量覆盖镜像版本: %s（.env 原值 %s）", envTag, cfg.AppImageTag))
		cfg.AppImageTag = envTag
	}
	if opts.Mode != "" {
		cfg.StorageMode = prompt.NormalizeStorageMode(opts.Mode)
		logInfo(fmt.Sprintf("  ▶ --mode 覆盖存储模式: %s", cfg.StorageMode))
	}
	if opts.MasterURL != "" && opts.MasterURL != "https://llm.kxpms.cn" {
		cfg.MasterURL = opts.MasterURL
		logInfo(fmt.Sprintf("  ▶ --master-url 覆盖: %s", cfg.MasterURL))
	}
	if opts.SkipActivation {
		cfg.SkipActivation = true
		logInfo("  ▶ --skip-activation 启用：install 末尾将跳过自动激活调用")
	}
	cfg.StorageMode = prompt.NormalizeStorageMode(cfg.StorageMode)
	if cfg.MasterURL == "" {
		cfg.MasterURL = "https://llm.kxpms.cn"
	}

	// 2b. 输出 storage mode / master URL 主日志（订阅者据此处对齐 B/C 行为）
	fmt.Printf("  ▶ 存储模式: %s\n", cfg.StorageMode)
	fmt.Printf("  ▶ 主控端 URL: %s\n", cfg.MasterURL)

	// 4. 加载/拉取镜像（4 层 fallback）
	// citus/redis 用上游原始名拉取（公网才有），成功后自动 retag 成 compose.yml 引用的 kx-* 名
	logStep("3/9", "加载/拉取 Docker 镜像")
	strategy := imgsrc.NewDefaultStrategy(installDir, imgsrc.LoadRegistryFromEnv(), imgsrc.LoadRegistryAuthFromEnv())

	// image: 实际拉取的镜像（原始名，公网可达）
	// alias: compose.yml 里引用的名字（拉取成功后自动 docker tag）
	type pullItem struct {
		spec  imgsrc.ImageSpec
		alias string
	}
	items := []pullItem{
		{spec: imgsrc.ImageSpec{Name: "kx-llm-gateway-go", Tag: cfg.AppImageTag}, alias: "kx-llm-gateway-go:latest"},
	}
	if !cfg.IsLite() {
		items = append(items,
			pullItem{spec: imgsrc.ImageSpec{Name: "citusdata/citus", Tag: "11.3.0"}, alias: "kx-citus:v11.3.0"},
			pullItem{spec: imgsrc.ImageSpec{Name: "redis", Tag: "7-alpine"}, alias: "kx-redis:v7-alpine"},
		)
	} else {
		logInfo("  ▶ lite 模式：跳过 citusdata/citus + redis 镜像拉取（使用 SQLite + 本地）")
	}
	for _, it := range items {
		if err := strategy.PullWithAlias(it.spec, it.alias, logInfo); err != nil {
			return fmt.Errorf("拉取镜像失败: %w", err)
		}
	}

	// 5. 写入 .env
	logStep("4/9", "生成 .env")
	env := secrets.NewEnvFile(filepath.Join(installDir, ".env"))
	if err := env.Write(envEntries(cfg)); err != nil {
		return fmt.Errorf("写入 .env 失败: %w", err)
	}
	logInfo("  ✅ .env (chmod 600, LF no BOM)")

	// 6. 创建容器外目录结构
	logStep("5/9", "创建持久化目录结构")
	if err := createDirectoryLayout(installDir); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	logInfo("  ✅ 9 个子目录创建完成")

	// 7. 写入 compose.yml + VERSION + 复制 installer 副本
	logStep("6/9", "写入配置文件")
	composePath := filepath.Join(installDir, "compose.yml")
	composeContent := composeYAML
	if cfg.IsLite() {
		composeContent = buildLiteComposeYAML(composeYAML)
		logInfo("  ▶ lite 模式：compose.yml 已剥离 kx-citus / kx-redis 服务（gateway 容器不依赖 PG/Redis）")
	}
	if err := os.WriteFile(composePath, composeContent, 0644); err != nil {
		return fmt.Errorf("写入 compose.yml 失败: %w", err)
	}
	logInfo("  ✅ compose.yml")

	// 7a. 写入 app/VERSION
	versionPath := filepath.Join(installDir, "app", "VERSION")
	if err := os.WriteFile(versionPath, []byte(cfg.AppImageTag+"\n"), 0644); err != nil {
		logInfo("  ⚠️  写入 VERSION 失败: " + err.Error())
	} else {
		logInfo("  ✅ app/VERSION")
	}

	// 7b. 复制当前 installer 到 bin/
	binDir := filepath.Join(installDir, "bin")
	if err := copyInstallerSelf(binDir); err != nil {
		logInfo("  ⚠️  复制 installer 副本失败: " + err.Error())
	} else {
		logInfo("  ✅ bin/llm-gw-installer")
	}

	// 7c. 复制 SQL 备份到 db/init/
	if err := copySQLBackup(installDir); err != nil {
		logInfo("  ⚠️  复制 SQL 备份失败: " + err.Error())
	} else {
		logInfo("  ✅ db/init/*.sql")
	}

	// 7d. 复制 MANIFEST.json 到 config/
	if err := copyManifest(installDir); err != nil {
		logInfo("  ⚠️  复制 MANIFEST 失败: " + err.Error())
	} else {
		logInfo("  ✅ config/MANIFEST.json")
	}

	// 8. 启动容器
	logStep("7/9", "启动 Docker 容器")
	compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
	if err := compose.Up(logInfo); err != nil {
		return fmt.Errorf("启动失败: %w", err)
	}

	// 9. 初始化数据库（lite 模式跳过：使用 SQLite，不需要 PG schema）
	logStep("8/9", "初始化数据库")
	if cfg.IsLite() {
		logInfo("  ▶ lite 模式：跳过 PG schema 初始化（使用 SQLite + 本地）")
		logInfo("  ✅ 数据库初始化（lite / 跳过）")
	} else {
		sqlDir, sqlCleanup, err := setupSQLDir()
		if err != nil {
			return fmt.Errorf("准备 SQL 文件失败: %w", err)
		}
		defer sqlCleanup()
		dbRunner := dbinit.NewRunner("kx-citus", "kxuser", "llm_gateway", sqlDir)
		if err := dbRunner.WaitForPG(60); err != nil {
			return fmt.Errorf("等待 PG: %w", err)
		}
		if err := dbRunner.InitSchema(logInfo); err != nil {
			return fmt.Errorf("初始化 DB 失败: %w", err)
		}
	}

	// 11. 健康检查
	logStep("9/9", "健康检查")
	hc := dockerutil.NewHealthChecker(cfg.AppPort, "kx-citus", "kx-redis", cfg.RedisPassword, "kxuser", "llm_gateway")
	health, _ := hc.RunAll(logInfo)

	if cfg.IsLite() {
		// lite 模式：仅校验 gateway 容器 + /healthz，PG/Redis/Schema 不适用
		logInfo("  ▶ lite 模式：PG/Redis/Schema 检查不适用，按 ✅ 通过")
		health.ContainersOK = true
		health.PGReadyOK = true
		health.RedisOK = true
		health.SchemaOK = true
	}

	// 12. 自动注册激活（失败不阻塞）
	logStep("10/10", "自动注册激活")
	if err := runAutoActivate(installDir, cfg); err != nil {
		logWarn(fmt.Sprintf("自动注册激活失败: %v（不影响安装）", err))
	}

	// 13. 写入报告
	reportPath := filepath.Join(installDir, "install-report.md")
	reportData := &report.InstallReportData{
		InstallerVersion: installerVersion,
		InstallTime:      report.Now(),
		OSInfo:           osInfo,
		Config:           cfg,
		AppImageTag:      cfg.AppImageTag,
		ImageSources: report.ImageSourceSummary{
			App:   "loaded/pulled (see log)",
			Citus: "loaded/pulled (see log)",
			Redis: "loaded/pulled (see log)",
		},
		Health: health,
	}
	if err := report.Write(reportPath, reportData, string(reportTemplate)); err != nil {
		logWarn(fmt.Sprintf("写入报告失败: %v", err))
	}

	// 输出总结
	printSummary(cfg, health)

	if !health.AllOK() {
		return fmt.Errorf("健康检查未全部通过，请查看 install-report.md")
	}
	return nil
}

// runAutoActivate 包装 activation.RunAutoActivate：从环境变量 + InstallConfig 构造参数，
// 任何失败都不阻塞主流程（仅 logWarn）。调用方（runInstall）也是 fail-open 处理。
func runAutoActivate(installDir string, cfg *prompt.InstallConfig) error {
	if cfg == nil {
		return fmt.Errorf("nil InstallConfig")
	}

	masterURL := os.Getenv("LLM_GATEWAY_MASTER_URL")
	if masterURL == "" {
		masterURL = cfg.MasterURL
	}
	if masterURL == "" {
		masterURL = "https://llm.kxpms.cn"
	}

	// INSTALL_SKIP_ACTIVATION 优先于 cfg.SkipActivation
	skip := cfg.SkipActivation
	if os.Getenv("INSTALL_SKIP_ACTIVATION") == "1" {
		skip = true
	}

	licenseKey := os.Getenv("INSTALL_LICENSE_KEY")
	trialEmail := os.Getenv("INSTALL_TRIAL_EMAIL")
	agreeTerms := strings.EqualFold(os.Getenv("INSTALL_AGREE_TERMS"), "true")

	if skip {
		logInfo("  ⏭  跳过（INSTALL_SKIP_ACTIVATION=1）")
	}

	logInfo("  ▶ 主控端: " + masterURL)
	if licenseKey != "" {
		logInfo("  ▶ 模式: 在线激活（INSTALL_LICENSE_KEY）")
	} else if trialEmail != "" && agreeTerms {
		logInfo("  ▶ 模式: 试用申请（INSTALL_TRIAL_EMAIL）")
	} else {
		logInfo("  ▶ 模式: 注册 + skipped（未提供 license key / trial email）")
	}

	err := activation.RunAutoActivate(context.Background(), activation.AutoActivateOptions{
		InstallDir:   installDir,
		MasterURL:    masterURL,
		LicenseKey:   licenseKey,
		TrialEmail:   trialEmail,
		AgreeTerms:   agreeTerms,
		StorageMode:  cfg.StorageMode,
		InstallerVer: installerVersion,
		Skip:         skip,
	})
	if err != nil {
		logWarn(fmt.Sprintf("  自动注册激活失败: %v", err))
		return err
	}

	// 读回 activation.json 用于结果展示
	statePath := filepath.Join(installDir, "state", "activation.json")
	if data, err := os.ReadFile(statePath); err == nil {
		logInfo("  ✅ state/activation.json 已写入")
		_ = data // activation status printed via logInfo above
	} else {
		logInfo("  ⚠️  未找到 state/activation.json")
	}
	return nil
}

// ── version 子命令 ─────────────────────────────────────────────

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "显示 installer 版本",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("llm-gw-installer v%s\n", installerVersion)
			fmt.Printf("Go: %s\n", runtime.Version())
			fmt.Printf("OS/Arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
		},
	}
}

// ── uninstall 子命令 ───────────────────────────────────────────

func uninstallCmd() *cobra.Command {
	var purge bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "卸载 llm-gateway-go",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUninstall(purge)
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "同时删除数据卷")
	return cmd
}

func runUninstall(purge bool) error {
	installDir, _ := os.Getwd()
	composePath := filepath.Join(installDir, "compose.yml")

	if _, err := os.Stat(composePath); os.IsNotExist(err) {
		return fmt.Errorf("当前目录未发现 compose.yml，请 cd 到安装目录")
	}

	compose := dockerutil.NewCompose(composePath, "llm-gateway-go", installDir)
	if err := compose.Down(logInfo, purge); err != nil {
		return err
	}

	if purge {
		logWarn("⚠️  --purge 模式：删除所有持久化数据")
		// 按新的目录结构（bind-mount 到容器外的实际路径）
		purgeDirs := []string{
			"db/data",     // PostgreSQL 数据
			"redis/data",  // Redis 数据
			"attachments", // 应用附件
			"app/logs",    // 应用日志
		}
		for _, dir := range purgeDirs {
			full := filepath.Join(installDir, dir)
			if err := os.RemoveAll(full); err != nil {
				logWarn(fmt.Sprintf("  删除 %s 失败: %v", dir, err))
			}
		}
		os.Remove(filepath.Join(installDir, ".env"))
		logInfo("✅ 已彻底清理（数据库、Redis、附件、日志、.env）")
	} else {
		logInfo("✅ 已停止（数据保留在 db/data、redis/data、attachments、app/logs）")
	}
	return nil
}

// ── 辅助函数 ────────────────────────────────────────────────────

func printBanner() {
	fmt.Println()
	fmt.Println("╔════════════════════════════════════════════════════════════════╗")
	// 自适应对齐：version 过长时截断，避免 strings.Repeat 负数 panic
	pad := 39 - len(installerVersion)
	if pad < 1 {
		pad = 1
	}
	fmt.Println("║  LLM Gateway 一键安装器 v" + installerVersion + strings.Repeat(" ", pad) + "║")
	fmt.Println("╚════════════════════════════════════════════════════════════════╝")
	fmt.Println()
}

func logStep(step, name string) {
	fmt.Println()
	fmt.Printf("▶ [%s] %s\n", step, name)
}

func logInfo(msg string) {
	fmt.Println(msg)
}

func logWarn(msg string) {
	fmt.Println("⚠️  " + msg)
}

func boolMark(b bool) string {
	if b {
		return "✅"
	}
	return "❌"
}

// readAppImageTag 读取应用镜像 tag（从 MANIFEST.json 或环境变量）
func readAppImageTag() string {
	if t := os.Getenv("APP_IMAGE_TAG"); t != "" {
		return t
	}
	// 尝试读 MANIFEST.json（用标准库 json 解析，避免手动字符串匹配的 bug）
	data, err := os.ReadFile("MANIFEST.json")
	if err == nil {
		var manifest struct {
			Images []struct {
				Name string `json:"name"`
				Tag  string `json:"tag"`
			} `json:"images"`
		}
		if json.Unmarshal(data, &manifest) == nil {
			for _, img := range manifest.Images {
				if img.Name == "kx-llm-gateway-go" && img.Tag != "" {
					return img.Tag
				}
			}
		}
	}
	return "latest"
}

// ── 目录结构相关 ─────────────────────────────────────────────────

// DirectoryLayout 客户机器上的部署目录结构
//
//	~/llm-gateway/
//	├── README.md              部署说明
//	├── .env                   所有 secrets（chmod 600）
//	├── compose.yml            docker-compose 全栈定义
//	├── install.sh / .ps1      入口脚本
//	├── uninstall.sh
//	├── bin/                   installer 副本（自更新用）
//	│   └── llm-gw-installer
//	├── config/                静态配置（git 可追踪）
//	│   ├── MANIFEST.json
//	│   └── env.template
//	├── app/                   应用相关
//	│   ├── VERSION
//	│   └── logs/              bind-mount → /var/log/llm-gateway
//	├── db/                    PostgreSQL
//	│   ├── data/              bind-mount → /var/lib/postgresql/data
//	│   ├── init/              SQL 初始化文件备份
//	│   │   ├── 00-prereqs.sql
//	│   ├── 01-schema.sql
//	│   └── 02-seed.sql
//	├── redis/                 Redis
//	│   └── data/              bind-mount → /data
//	├── attachments/           bind-mount → /opt/llm-gateway-go/data/attachments
//	├── raw-logs/              bind-mount → /opt/llm-gateway-go/data/raw-logs
//	├── backups/               bind-mount → /opt/llm-gateway-go/data/backups
//	│   ├── daily/
//	│   └── manual/
//	└── reports/               部署/运行报告
//	    └── install-report.md
type DirectoryLayout struct {
	Root string
}

// createDirectoryLayout 创建完整的目录结构
func createDirectoryLayout(root string) error {
	layout := DirectoryLayout{Root: root}

	dirs := []string{
		// 一级目录
		"bin",
		"config",
		"app",
		"app/logs",
		"db",
		"db/data",
		"db/init",
		"redis",
		"redis/data",
		"attachments",
		"raw-logs",
		"backups",
		"backups/daily",
		"backups/manual",
		"reports",
	}

	for _, d := range dirs {
		full := filepath.Join(root, d)
		if err := os.MkdirAll(full, 0755); err != nil {
			return fmt.Errorf("创建 %s 失败: %w", d, err)
		}
	}

	// 写入每个目录的 .gitkeep（防止空目录被 git 忽略）
	for _, d := range dirs {
		gitkeep := filepath.Join(root, d, ".gitkeep")
		_ = os.WriteFile(gitkeep, []byte("# 持久化目录，请勿删除\n"), 0644)
	}

	// 写入 README.md 解释目录结构
	readme := layout.GenerateReadme()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(readme), 0644); err != nil {
		return err
	}

	return nil
}

// GenerateReadme 生成目录结构说明
func (l DirectoryLayout) GenerateReadme() string {
	return fmt.Sprintf(`# llm-gateway-go 部署目录

本目录包含 llm-gateway-go 的全部部署内容，所有数据均在容器外持久化。

## 目录结构

| 目录 | 用途 | 容器内路径 |
|------|------|------------|
| ` + "`./bin/`" + ` | installer 副本（自更新用） | - |
| ` + "`./config/`" + ` | 静态配置（MANIFEST/env 模板） | - |
| ` + "`./app/`" + ` | 应用版本文件 | - |
| ` + "`./app/logs/`" + ` | ⭐ 应用日志 | /var/log/llm-gateway |
| ` + "`./db/data/`" + ` | ⭐ PostgreSQL 数据 | /var/lib/postgresql/data |
| ` + "`./db/init/`" + ` | SQL 初始化文件备份 | - |
| ` + "`./redis/data/`" + ` | ⭐ Redis 数据 | /data |
| ` + "`./attachments/`" + ` | ⭐ 应用附件 | /opt/llm-gateway-go/data/attachments |
| ` + "`./raw-logs/`" + ` | ⭐ 原始请求/响应日志 | /opt/llm-gateway-go/data/raw-logs |
| ` + "`./backups/`" + ` | ⭐ 数据库降级/全栈备份 | /opt/llm-gateway-go/data/backups |
| ` + "`./reports/`" + ` | 部署报告 | - |

⭐ = bind-mount，容器重启数据不丢失

## 数据持久化保证

所有关键数据（数据库、Redis、附件、日志）都通过 bind-mount 映射到此目录下：

- **容器删除/重建**：数据完整保留
- **Docker 重启**：数据完整保留
- **机器重启**：数据完整保留
- **卸载（--purge）**：删除此目录后才会清理

## 备份建议

定期备份以下目录：
- ` + "`./db/data/`" + ` （最关键，包含全部业务数据）
- ` + "`./redis/data/`" + ` （缓存数据）
- ` + "`./attachments/`" + ` （用户上传文件）
- ` + "`./.env`" + ` （所有 secrets）

或者运行 ` + "`./bin/llm-gw-installer backup`" + `（如已实现）。
`)
}

// copyInstallerSelf 复制当前运行的 installer 副本到 bin/
func copyInstallerSelf(binDir string) error {
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return err
	}

	selfPath, err := os.Executable()
	if err != nil {
		return err
	}

	dst := filepath.Join(binDir, "llm-gw-installer")
	// Windows 加 .exe 后缀
	if runtime.GOOS == "windows" {
		dst += ".exe"
	}

	// 读取自身二进制
	data, err := os.ReadFile(selfPath)
	if err != nil {
		return err
	}

	// 写入目标位置
	mode := os.FileMode(0755)
	if err := os.WriteFile(dst, data, mode); err != nil {
		return err
	}

	return nil
}

// copySQLBackup 复制 embed SQL 到 db/init/
func copySQLBackup(root string) error {
	initDir := filepath.Join(root, "db", "init")
	if err := os.MkdirAll(initDir, 0755); err != nil {
		return err
	}

	files := embeddedSQLFiles
	for name, content := range files {
		path := filepath.Join(initDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			return err
		}
	}
	return nil
}

// copyManifest 复制 MANIFEST.json 到 config/
func copyManifest(root string) error {
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return err
	}

	// 如果存在 MANIFEST.json（从 release 包带来），复制
	srcManifest := filepath.Join(root, "MANIFEST.json")
	if data, err := os.ReadFile(srcManifest); err == nil {
		dst := filepath.Join(configDir, "MANIFEST.json")
		return os.WriteFile(dst, data, 0644)
	}

	// 否则生成一个简化的
	manifest := fmt.Sprintf(`{
  "version": "%s",
  "installed_at": "%s",
  "installer_version": "%s"
}
`, os.Getenv("APP_IMAGE_TAG"), report.Now(), installerVersion)

	return os.WriteFile(filepath.Join(configDir, "MANIFEST.json"), []byte(manifest), 0644)
}

// envEntries 构造 .env 条目
func envEntries(cfg *prompt.InstallConfig) map[string]string {
	skipActivation := "0"
	if cfg.SkipActivation {
		skipActivation = "1"
	}
	storageMode := cfg.StorageMode
	if storageMode == "" {
		storageMode = "full"
	}
	masterURL := cfg.MasterURL
	if masterURL == "" {
		masterURL = "https://llm.kxpms.cn"
	}
	return map[string]string{
		"APP_IMAGE_TAG":                         cfg.AppImageTag,
		"PG_PORT":                               strconvItoa(cfg.PGPort),
		"POSTGRES_PASSWORD":                     cfg.PGPassword,
		"REDIS_PORT":                            strconvItoa(cfg.RedisPort),
		"REDIS_PASSWORD":                        cfg.RedisPassword,
		"APP_PORT":                              strconvItoa(cfg.AppPort),
		"LLM_GATEWAY_API_KEY":                   cfg.APIKey,
		"LLM_GATEWAY_ADMIN_API_KEY":             cfg.AdminAPIKey,
		"LLM_GATEWAY_JWT_SECRET":                cfg.JWTSecret,
		"LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY": cfg.CredEncryptKey,
		// 新增：lite / full 存储模式切换（运行时由 cmd/gateway 的 storage_mode_init 读取）
		"LLM_GATEWAY_STORAGE_MODE": storageMode,
		// 新增：主控端 URL（license 激活 / 心跳）
		"LLM_GATEWAY_MASTER_URL": masterURL,
		// 新增：install 末尾是否跳过自动激活（由子代理 B 接管实际调用）
		"INSTALL_SKIP_ACTIVATION": skipActivation,
	}
}

func strconvItoa(n int) string {
	return fmt.Sprintf("%d", n)
}

// buildLiteComposeYAML 在 lite 模式下从完整 compose.yml 中剥离 kx-citus / kx-redis
// 两个 top-level service，并清理 llm-gateway-go 的 depends_on / DATABASE_URL / Redis 环境。
// 不修改 embeddata 原文件（只读），运行时基于原 yaml 生成精简版。
//
// 剥离规则（保留容器外注释与目录结构，但服务定义剔除）：
//   - 跳过 service 名 = "citus" 的整段（直到下一个顶级键或 services: 结束）
//   - 跳过 service 名 = "redis" 的整段
//   - llm-gateway-go 的 depends_on 整块（4 空格头 + 子项）也一并移除
//   - llm-gateway-go 内部指向 PG/Redis 的 env 行（DATABASE_URL / REDIS_ADDR / REDIS_PASSWORD）也移除
//
// 由于不引入 yaml 依赖，剥离按文本块（缩进级别）进行；按行首空格数判定归属。
func buildLiteComposeYAML(full []byte) []byte {
	lines := strings.Split(string(full), "\n")
	out := make([]string, 0, len(lines))
	skipService := ""    // 当前正在剥离的 service 名（citus/redis）
	inDependsOn := false // 是否在 llm-gateway-go.depends_on 块内
	headerDone := false  // 头注释块结束（出现首个非注释非空行）

	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)

		// lite 模式修正头注释：移除 PG/Redis 相关描述，避免误导 lite 用户
		if !headerDone {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				switch {
				case strings.Contains(trimmed, "全栈 docker-compose"):
					out = append(out, "# llm-gateway-go docker-compose（lite 模式：SQLite + 本地，无 PG/Redis）")
				case strings.Contains(trimmed, "PostgreSQL 数据"):
					out = append(out, "#   ├── (lite 模式：无 PG —— 数据落 SQLite 本地文件)")
				case strings.Contains(trimmed, "redis/data"):
					continue // 该行整行丢弃
				default:
					out = append(out, line)
				}
				continue
			}
			headerDone = true
			out = append(out, line)
			continue
		}

		// 顶级 service 定义：以 2 空格缩进的 "  name:" 形式
		if indent == 2 && strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "&") {
			name := strings.TrimSuffix(trimmed, ":")
			if name == "citus" || name == "redis" {
				skipService = name
				inDependsOn = false
				continue
			}
			skipService = "" // 其他顶级键（含 llm-gateway-go）保留
		}

		if skipService != "" {
			continue
		}

		// llm-gateway-go 服务内部：剥离 depends_on 整块（4 空格头 + 6 空格子项）
		if strings.HasPrefix(line, "    depends_on:") {
			inDependsOn = true
			continue
		}
		if inDependsOn {
			// 仍在 depends_on 块内直到缩进回到 ≤2 空格（顶级）或 ≤4 空格回到服务主键层级
			if indent <= 4 {
				inDependsOn = false
			} else {
				continue
			}
		}

		// 剥离指向 PG/Redis 的 env 行（保留无害但移除更清晰）
		if strings.HasPrefix(line, "      DATABASE_URL:") ||
			strings.HasPrefix(line, "      LLM_GATEWAY_REDIS_ADDR:") ||
			strings.HasPrefix(line, "      LLM_GATEWAY_REDIS_PASSWORD:") {
			continue
		}

		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}

// setupSQLDir 把 embed 的 SQL 写到临时目录，返回目录路径和清理函数。
// 调用方必须 defer 调用 cleanup 以释放临时目录。
func setupSQLDir() (string, func(), error) {
	tmp, err := os.MkdirTemp("", "llm-gw-sql-")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }

	files := embeddedSQLFiles
	for name, content := range files {
		path := filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("创建 %s 失败: %w", filepath.Dir(name), err)
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("写入 %s 失败: %w", name, err)
		}
	}
	return tmp, cleanup, nil
}

func printSummary(cfg *prompt.InstallConfig, health *dockerutil.HealthReport) {
	fmt.Println()
	fmt.Println("╔════════════════════════════════════════════════════════════════╗")
	fmt.Println("║  ✅ 部署完成                                                  ║")
	fmt.Println("╠════════════════════════════════════════════════════════════════╣")
	fmt.Println("║                                                                ║")
	fmt.Printf("║  服务地址:    http://localhost:%-5d                            ║\n", cfg.AppPort)
	fmt.Printf("║  健康检查:    http://localhost:%-5d/healthz                    ║\n", cfg.AppPort)
	fmt.Printf("║                                                                ║\n")
	fmt.Printf("║  部署报告:    %s/install-report.md         ║\n", cfg.InstallPath)
	fmt.Printf("║  配置:        %s/.env (chmod 600)             ║\n", cfg.InstallPath)
	fmt.Printf("║                                                                ║\n")
	fmt.Printf("║  重启: docker compose -f %s/compose.yml restart     ║\n", cfg.InstallPath)
	fmt.Printf("║  日志: docker compose -f %s/compose.yml logs -f      ║\n", cfg.InstallPath)
	fmt.Printf("║  停止: docker compose -f %s/compose.yml down         ║\n", cfg.InstallPath)
	fmt.Printf("║  卸载: llm-gw-installer uninstall --purge                   ║\n")
	fmt.Println("║                                                                ║")
	fmt.Println("╚════════════════════════════════════════════════════════════════╝")
	fmt.Println()
	fmt.Println("健康检查:")
	fmt.Println(health.String())
}
