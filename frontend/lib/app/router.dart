import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../core/utils/deferred.dart';
// Heavier / less-visited screens are deferred: separate download chunks on web.
import '../features/admin/presentation/admin_page.dart' deferred as admin;
import '../features/assets/presentation/asset_page.dart' deferred as asset_page;
import '../features/assets/presentation/assets_page.dart' deferred as assets;
import '../features/assets/presentation/device_page.dart' deferred as device_page;
import '../features/assets/presentation/ingest_keys_page.dart' deferred as ingest_keys;
import '../features/assets/presentation/meter_page.dart' deferred as meter_page;
import '../features/assets/presentation/vendor_connections_page.dart' deferred as vendors;
import '../features/auth/application/auth_controller.dart';
import '../features/auth/presentation/change_password_page.dart' deferred as change_password;
import '../features/auth/presentation/sign_in_page.dart';
import '../features/farm/presentation/farm_map_page.dart' deferred as farm_map;
import '../features/farm/presentation/farms_page.dart' deferred as farms;
import '../features/farm/presentation/plant_page.dart' deferred as plant_page;
import '../features/farm/presentation/plot_grid_page.dart' deferred as plot_grid;
import '../features/harvest/presentation/harvest_page.dart' deferred as harvest;
import '../features/harvest/presentation/lot_scan_page.dart' deferred as lot_scan;
import '../features/harvest/presentation/lot_trace_page.dart' deferred as lot_trace;
import '../features/harvest/presentation/recall_page.dart' deferred as recall;
import '../features/insights/presentation/ask_page.dart' deferred as ask;
import '../features/insights/presentation/insights_page.dart' deferred as insights;
import '../features/ledger/presentation/account_ledger_page.dart' deferred as account_ledger;
import '../features/ledger/presentation/books_page.dart' deferred as books;
import '../features/livestock/presentation/animal_page.dart' deferred as animal_page;
import '../features/livestock/presentation/group_page.dart' deferred as group_page;
import '../features/livestock/presentation/livestock_page.dart' deferred as livestock;
import '../features/livestock/presentation/production.dart' deferred as production;
import '../features/loans/presentation/loan_page.dart' deferred as loan;
import '../features/loans/presentation/loans_page.dart' deferred as loans;
import '../features/media/media_page.dart' deferred as media;
import '../features/money/presentation/money_page.dart' deferred as money;
import '../features/money/presentation/payment_form_page.dart' deferred as payment_form;
import '../features/money/presentation/worker_page.dart' deferred as worker;
import '../features/records/presentation/documents.dart' deferred as inspection;
import '../features/records/presentation/gate_page.dart' deferred as gate;
import '../features/records/presentation/incident_page.dart' deferred as incident_page;
import '../features/records/presentation/records_page.dart' deferred as records;
import '../features/settings/alert_settings_page.dart' deferred as alert_settings;
import '../features/settings/notifications_page.dart' deferred as notifications;
import '../features/settings/settings_page.dart' deferred as settings;
import '../features/stock/presentation/approval_rules_page.dart' deferred as approval_rules;
import '../features/stock/presentation/approvals_page.dart' deferred as approvals;
import '../features/stock/presentation/item_page.dart' deferred as item;
import '../features/stock/presentation/procurement_forms.dart' deferred as procurement_forms;
import '../features/stock/presentation/purchase_form_page.dart' deferred as purchase_form;
import '../features/stock/presentation/purchase_page.dart' deferred as purchase_page;
import '../features/stock/presentation/rfq_page.dart' deferred as rfq_page;
import '../features/stock/presentation/stock_page.dart' deferred as stock;
import '../features/stock/presentation/trip_form_page.dart' deferred as trip_form;
import '../features/stock/presentation/trip_page.dart' deferred as trip_page;
import '../features/team/presentation/role_page.dart' deferred as role;
import '../features/team/presentation/team_page.dart' deferred as team;
import '../features/work/presentation/batch_page.dart' deferred as batch_page;
import '../features/work/presentation/nursery_page.dart' deferred as nursery_page;
import '../features/work/presentation/observation_page.dart' deferred as observation_page;
import '../features/work/presentation/task_page.dart' deferred as task_page;
import '../features/work/presentation/today_page.dart';
import '../features/work/presentation/work_page.dart' deferred as work;
import '../shared/widgets/app_shell.dart';

/// Bottom-nav / rail destinations. Add a tab = add an entry here + a branch below.
const destinations = [
  (icon: Icons.today_outlined, selected: Icons.today, label: 'Today'),
  (icon: Icons.agriculture_outlined, selected: Icons.agriculture, label: 'Farm'),
  (icon: Icons.task_alt_outlined, selected: Icons.task_alt, label: 'Work'),
  (icon: Icons.account_balance_wallet_outlined, selected: Icons.account_balance_wallet, label: 'Money'),
  (icon: Icons.settings_outlined, selected: Icons.settings, label: 'Settings'),
  // Branch 5 (M12, optional module): shown before Settings, see tabOrder in core/access/org_access.dart.
  (icon: Icons.pets_outlined, selected: Icons.pets, label: 'Animals'),
];

const _publicPaths = {'/sign-in'};
const _changePassword = '/change-password';

final routerProvider = Provider<GoRouter>((ref) {
  // Bridge Riverpod → Listenable so GoRouter re-runs redirect on auth changes.
  final refresh = ValueNotifier<int>(0);
  ref.listen(authControllerProvider, (_, _) => refresh.value++);
  ref.onDispose(refresh.dispose);

  return GoRouter(
    initialLocation: '/',
    refreshListenable: refresh,
    redirect: (context, state) {
      final auth = ref.read(authControllerProvider);
      final path = state.matchedLocation;
      final isPublic = _publicPaths.contains(path);
      if (auth is AuthUnknown) {
        return path == '/splash' ? null : '/splash?from=${Uri.encodeComponent(state.uri.toString())}';
      }
      if (auth is AuthSignedOut && !isPublic) {
        final from = path == '/splash' ? state.uri.queryParameters['from'] : state.uri.toString();
        return '/sign-in${from == null || from == '/' ? '' : '?from=${Uri.encodeComponent(from)}'}';
      }
      // Temporary password (issued by an admin or owner): nothing else until it is replaced.
      if (auth is AuthSignedIn && auth.user.mustChangePassword) return path == _changePassword ? null : _changePassword;
      if (auth is AuthSignedIn && path == _changePassword) return '/';
      if (auth is AuthSignedIn && (isPublic || path == '/splash')) {
        return state.uri.queryParameters['from'] ?? (auth.user.isPlatformAdmin ? '/admin' : '/');
      }
      // Platform staff have no farm: their home is the admin panel. Farmers never reach it.
      if (auth is AuthSignedIn && auth.user.isPlatformAdmin && path == '/') return '/admin';
      if (auth is AuthSignedIn && !auth.user.isPlatformAdmin && path.startsWith('/admin')) return '/';
      return null;
    },
    routes: [
      GoRoute(
        path: '/splash',
        builder: (_, _) => const Scaffold(body: Center(child: CircularProgressIndicator())),
      ),
      GoRoute(path: '/sign-in', builder: (_, _) => const SignInPage()),
      GoRoute(
        path: _changePassword,
        builder: (_, _) => DeferredPage(change_password.loadLibrary, () => change_password.ChangePasswordPage()),
      ),
      GoRoute(path: '/admin', builder: (_, _) => DeferredPage(admin.loadLibrary, () => admin.AdminPage())),
      StatefulShellRoute.indexedStack(
        builder: (_, _, shell) => AppShell(shell: shell),
        branches: [
          StatefulShellBranch(
            routes: [GoRoute(path: '/', builder: (_, _) => const TodayPage())],
          ),
          StatefulShellBranch(
            routes: [
              GoRoute(
                path: '/farm',
                builder: (_, _) => DeferredPage(farms.loadLibrary, () => farms.FarmsPage()),
                routes: [
                  GoRoute(
                    path: 'plot/:plotId',
                    builder: (_, s) => DeferredPage(
                      plot_grid.loadLibrary,
                      () => plot_grid.PlotGridPage(
                        plotId: s.pathParameters['plotId']!,
                        title: s.uri.queryParameters['title'],
                      ),
                    ),
                  ),
                  GoRoute(
                    path: 'plant/:plantId',
                    builder: (_, s) => DeferredPage(
                      plant_page.loadLibrary,
                      () => plant_page.PlantPage(plantId: s.pathParameters['plantId']!, code: s.uri.queryParameters['code']),
                    ),
                  ),
                  GoRoute(
                    path: ':id',
                    builder: (_, s) =>
                        DeferredPage(farm_map.loadLibrary, () => farm_map.FarmMapPage(farmId: s.pathParameters['id']!)),
                  ),
                ],
              ),
            ],
          ),
          StatefulShellBranch(
            routes: [
              GoRoute(
                path: '/work',
                builder: (_, _) => DeferredPage(work.loadLibrary, () => work.WorkPage()),
                routes: [
                  GoRoute(
                    path: 'task/:id',
                    builder: (_, s) =>
                        DeferredPage(task_page.loadLibrary, () => task_page.TaskPage(taskId: s.pathParameters['id']!)),
                  ),
                  GoRoute(
                    path: 'observation/:id',
                    builder: (_, s) => DeferredPage(
                      observation_page.loadLibrary,
                      () => observation_page.ObservationPage(observationId: s.pathParameters['id']!),
                    ),
                  ),
                  GoRoute(
                    path: 'batch/:id',
                    builder: (_, s) =>
                        DeferredPage(batch_page.loadLibrary, () => batch_page.BatchPage(batchId: s.pathParameters['id']!)),
                  ),
                  GoRoute(
                    path: 'nursery/:id',
                    builder: (_, s) => DeferredPage(
                      nursery_page.loadLibrary,
                      () => nursery_page.NurseryPage(batchId: s.pathParameters['id']!),
                    ),
                  ),
                ],
              ),
            ],
          ),
          StatefulShellBranch(
            routes: [
              GoRoute(
                path: '/money',
                builder: (_, _) => DeferredPage(money.loadLibrary, () => money.MoneyPage()),
                routes: [
                  GoRoute(
                    path: 'payment',
                    builder: (_, s) => DeferredPage(
                      payment_form.loadLibrary,
                      () => payment_form.PaymentFormPage(paymentId: s.uri.queryParameters['id']),
                    ),
                  ),
                  GoRoute(
                    path: 'books',
                    builder: (_, _) => DeferredPage(books.loadLibrary, () => books.BooksPage()),
                    routes: [
                      GoRoute(
                        path: 'account/:id',
                        builder: (_, s) => DeferredPage(
                          account_ledger.loadLibrary,
                          () => account_ledger.AccountLedgerPage(
                            accountId: s.pathParameters['id']!,
                            name: s.uri.queryParameters['name'],
                            from: s.uri.queryParameters['from'],
                            to: s.uri.queryParameters['to'],
                          ),
                        ),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'loans',
                    builder: (_, _) => DeferredPage(loans.loadLibrary, () => loans.LoansPage()),
                    routes: [
                      GoRoute(
                        path: ':id',
                        builder: (_, s) =>
                            DeferredPage(loan.loadLibrary, () => loan.LoanPage(loanId: s.pathParameters['id']!)),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'worker/:id',
                    builder: (_, s) => DeferredPage(
                      worker.loadLibrary,
                      () => worker.WorkerPage(personId: s.pathParameters['id']!, name: s.uri.queryParameters['name']),
                    ),
                  ),
                ],
              ),
            ],
          ),
          StatefulShellBranch(
            routes: [
              GoRoute(
                path: '/settings',
                builder: (_, _) => DeferredPage(settings.loadLibrary, () => settings.SettingsPage()),
                routes: [
                  GoRoute(path: 'files', builder: (_, _) => DeferredPage(media.loadLibrary, () => media.MediaPage())),
                  GoRoute(
                    path: 'notifications',
                    builder: (_, _) => DeferredPage(notifications.loadLibrary, () => notifications.NotificationsPage()),
                  ),
                  GoRoute(
                    path: 'alerts',
                    builder: (_, _) => DeferredPage(alert_settings.loadLibrary, () => alert_settings.AlertSettingsPage()),
                  ),
                  GoRoute(
                    path: 'stock',
                    builder: (_, _) => DeferredPage(stock.loadLibrary, () => stock.StockPage()),
                    routes: [
                      GoRoute(
                        path: 'item/:id',
                        builder: (_, s) => DeferredPage(
                          item.loadLibrary,
                          () => item.ItemPage(itemId: s.pathParameters['id']!, name: s.uri.queryParameters['name']),
                        ),
                      ),
                      GoRoute(
                        path: 'purchase',
                        builder: (_, s) => DeferredPage(
                          purchase_form.loadLibrary,
                          () => purchase_form.PurchaseFormPage(purchaseId: s.uri.queryParameters['id']),
                        ),
                      ),
                      GoRoute(
                        path: 'po/:id',
                        builder: (_, s) => DeferredPage(
                          purchase_page.loadLibrary,
                          () => purchase_page.PurchasePage(purchaseId: s.pathParameters['id']!),
                        ),
                      ),
                      GoRoute(
                        path: 'request',
                        builder: (_, s) => DeferredPage(
                          procurement_forms.loadLibrary,
                          () => procurement_forms.RequestFormPage(requestId: s.uri.queryParameters['id']),
                        ),
                      ),
                      GoRoute(
                        path: 'rfq-form',
                        builder: (_, s) => DeferredPage(
                          procurement_forms.loadLibrary,
                          () => procurement_forms.RFQFormPage(
                            rfqId: s.uri.queryParameters['id'],
                            requestId: s.uri.queryParameters['request'],
                          ),
                        ),
                      ),
                      GoRoute(
                        path: 'rfq/:id',
                        builder: (_, s) => DeferredPage(
                          rfq_page.loadLibrary,
                          () => rfq_page.RFQPage(rfqId: s.pathParameters['id']!),
                        ),
                      ),
                      GoRoute(
                        path: 'trip-form',
                        builder: (_, s) => DeferredPage(
                          trip_form.loadLibrary,
                          () => trip_form.TripFormPage(
                            tripId: s.uri.queryParameters['id'],
                            saleId: s.uri.queryParameters['sale'],
                          ),
                        ),
                      ),
                      GoRoute(
                        path: 'trip/:id',
                        builder: (_, s) => DeferredPage(
                          trip_page.loadLibrary,
                          () => trip_page.TripPage(tripId: s.pathParameters['id']!),
                        ),
                      ),
                      GoRoute(
                        path: 'rules',
                        builder: (_, _) =>
                            DeferredPage(approval_rules.loadLibrary, () => approval_rules.ApprovalRulesPage()),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'assets',
                    builder: (_, _) => DeferredPage(assets.loadLibrary, () => assets.AssetsPage()),
                    routes: [
                      GoRoute(
                        path: 'asset/:id',
                        builder: (_, s) =>
                            DeferredPage(asset_page.loadLibrary, () => asset_page.AssetPage(assetId: s.pathParameters['id']!)),
                      ),
                      GoRoute(
                        path: 'meter/:id',
                        builder: (_, s) =>
                            DeferredPage(meter_page.loadLibrary, () => meter_page.MeterPage(meterId: s.pathParameters['id']!)),
                      ),
                      GoRoute(
                        path: 'device/:id',
                        builder: (_, s) => DeferredPage(
                          device_page.loadLibrary,
                          () => device_page.DevicePage(deviceId: s.pathParameters['id']!),
                        ),
                      ),
                      GoRoute(
                        path: 'keys',
                        builder: (_, _) => DeferredPage(ingest_keys.loadLibrary, () => ingest_keys.IngestKeysPage()),
                      ),
                      GoRoute(
                        path: 'vendors',
                        builder: (_, _) => DeferredPage(vendors.loadLibrary, () => vendors.VendorConnectionsPage()),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'gate',
                    builder: (_, _) => DeferredPage(gate.loadLibrary, () => gate.GatePage()),
                  ),
                  GoRoute(
                    path: 'records',
                    builder: (_, _) => DeferredPage(records.loadLibrary, () => records.RecordsPage()),
                    routes: [
                      GoRoute(
                        path: 'inspection/:id',
                        builder: (_, s) => DeferredPage(
                          inspection.loadLibrary,
                          () => inspection.InspectionPage(id: s.pathParameters['id']!),
                        ),
                      ),
                      GoRoute(
                        path: 'incident/:id',
                        builder: (_, s) => DeferredPage(
                          incident_page.loadLibrary,
                          () => incident_page.IncidentPage(incidentId: s.pathParameters['id']!),
                        ),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'insights',
                    builder: (_, _) => DeferredPage(insights.loadLibrary, () => insights.InsightsPage()),
                  ),
                  GoRoute(
                    path: 'ask',
                    builder: (_, _) => DeferredPage(ask.loadLibrary, () => ask.AskPage()),
                  ),
                  GoRoute(
                    path: 'harvest',
                    builder: (_, _) => DeferredPage(harvest.loadLibrary, () => harvest.HarvestPage()),
                    routes: [
                      GoRoute(
                        path: 'lot/:id',
                        builder: (_, s) => DeferredPage(
                          lot_trace.loadLibrary,
                          () => lot_trace.LotTracePage(lotId: s.pathParameters['id']!, code: s.uri.queryParameters['code']),
                        ),
                      ),
                      GoRoute(
                        path: 'scan',
                        builder: (_, _) => DeferredPage(lot_scan.loadLibrary, () => lot_scan.LotScanPage()),
                      ),
                      GoRoute(
                        path: 'recall',
                        builder: (_, s) => DeferredPage(
                          recall.loadLibrary,
                          () => recall.RecallPage(lotId: s.uri.queryParameters['lot'], code: s.uri.queryParameters['code']),
                        ),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'team',
                    builder: (_, _) => DeferredPage(team.loadLibrary, () => team.TeamPage()),
                    routes: [
                      GoRoute(
                        path: 'role',
                        builder: (_, s) =>
                            DeferredPage(role.loadLibrary, () => role.RolePage(roleId: s.uri.queryParameters['id'])),
                      ),
                    ],
                  ),
                  GoRoute(
                    path: 'approvals',
                    builder: (_, _) => DeferredPage(approvals.loadLibrary, () => approvals.ApprovalsPage()),
                  ),
                ],
              ),
            ],
          ),
          // Branch 5: Animals (M12 livestock, optional module).
          StatefulShellBranch(
            routes: [
              GoRoute(
                path: '/livestock',
                builder: (_, _) => DeferredPage(livestock.loadLibrary, () => livestock.LivestockPage()),
                routes: [
                  GoRoute(
                    path: 'animal/:id',
                    builder: (_, s) =>
                        DeferredPage(animal_page.loadLibrary, () => animal_page.AnimalPage(animalId: s.pathParameters['id']!)),
                  ),
                  GoRoute(
                    path: 'group/:id',
                    builder: (_, s) =>
                        DeferredPage(group_page.loadLibrary, () => group_page.GroupPage(groupId: s.pathParameters['id']!)),
                  ),
                  GoRoute(
                    path: 'group/:id/session',
                    builder: (_, s) => DeferredPage(
                      production.loadLibrary,
                      () => production.ProductionSessionPage(groupId: s.pathParameters['id']!),
                    ),
                  ),
                ],
              ),
            ],
          ),
        ],
      ),
    ],
    errorBuilder: (_, s) => Scaffold(body: Center(child: Text('Page not found: ${s.uri.path}'))),
  );
});
