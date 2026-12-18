# Changelog

All notable changes to **MyGo Stack** are documented in this file.

## [v0.6.0](https://github.com/Cyenoch/mygostack/compare/v0.5.1...v0.6.0) — 2026-12-18


### Features

- **query,db,form:** Adopt mygo beta.14 native AsyncSource and Form.PreventPop ([662e030](https://github.com/Cyenoch/mygostack/commit/662e030c2bccd01b1bdbe9d1426a68fd1b9bf849))
- **router:** Adopt mygo beta.14 native history, guards, keep-alive, and transitions ([3ac714a](https://github.com/Cyenoch/mygostack/commit/3ac714a9b80e5f30007184294bd3c25b7edad9cb))


### Documentation

- **readme,site:** Document mygo beta.14 APIs and bump site metadata to v0.6.0 ([5f26518](https://github.com/Cyenoch/mygostack/commit/5f26518a3acd68e6de875bdfd3504e6c595b724b))


### Refactor & Chore

- Apply gofmt alignment across remaining packages ([1aca665](https://github.com/Cyenoch/mygostack/commit/1aca6659cf883fb84ec7418b55d93a66b1e64a06))
- **deps:** Upgrade egoist/mygo to v1.0.0-beta.14 ([795c510](https://github.com/Cyenoch/mygostack/commit/795c51043cbb6fa6f23926af2851e4d5d857db89))

## [v0.5.1](https://github.com/Cyenoch/mygostack/compare/v0.5.0...v0.5.1) — 2026-12-16


### Bug Fixes

- **pace,ai:** Fix zero-epoch Wait spacing and hydrated paused-turn Finish preservation ([8ae550e](https://github.com/Cyenoch/mygostack/commit/8ae550e83d73b6b9f5e9ca1e1a24d9b9d6d0c3db))
- **site:** Give AI playground action bar cross-platform font margin ([099d656](https://github.com/Cyenoch/mygostack/commit/099d65602ad10cf0d4b0a5231de298a75d6059cf))


### Refactor & Chore

- **site:** Bump site version metadata to v0.5.1 ([d907514](https://github.com/Cyenoch/mygostack/commit/d907514c5d3499421e7a69a8b177c8b4a1d3460c))
- **oracle:** Close mutant-schemata gaps across db, router, history, action, pace, and ai ([73ddfb8](https://github.com/Cyenoch/mygostack/commit/73ddfb8e355c8b8d22f558c23e7a8e071f163238))
- **oracle:** Add internal/cmd/oraclegaps AST mutant-schemata audit tool ([9a77867](https://github.com/Cyenoch/mygostack/commit/9a77867741d351fb3800e1d999537e1a55455dfb))
- **oracle:** Add Wave 2B Model-Based Oracles for action, fuzzy, pace, and ai ([1f43ba2](https://github.com/Cyenoch/mygostack/commit/1f43ba2ddd90b5539190ab06224b0ae1842082fe))

## [v0.5.0](https://github.com/Cyenoch/mygostack/compare/v0.4.0...v0.5.0) — 2026-12-16


### Features

- **site:** Add live interactive AI Playground and 12-package catalog ([b2f51e0](https://github.com/Cyenoch/mygostack/commit/b2f51e0508baf03723c6a1c39642a0843e2b8885))
- **codegen:** Add //mygostack:tool struct-to-JSON-Schema generator ([4dfb547](https://github.com/Cyenoch/mygostack/commit/4dfb547b39464e52ee18b214dd2532f77f4c8074))
- **ai:** Add zero-vendor headless streaming and agent UI client package ([0a2c7cd](https://github.com/Cyenoch/mygostack/commit/0a2c7cd2c8e379a6c33088948b34b06cd772688c))
- **site:** Upgrade Action Playground for mygostack v0.4.0 hotkey capabilities ([c02ddfa](https://github.com/Cyenoch/mygostack/commit/c02ddfa946d81e827ffc829767783c2c179dfe59))


### Bug Fixes

- **router,selection:** Fix QueryWriter order, same-location Push cancel, and selection reconciliation bugs ([619dd94](https://github.com/Cyenoch/mygostack/commit/619dd9402fcb1b919208ae157c4fc969c9440bf6))


### Documentation

- **readme:** Update README for v0.5.0 with ai package and //mygostack:tool ([f675f0d](https://github.com/Cyenoch/mygostack/commit/f675f0dd643f8a731c5af669f5dba7d2f08e3cc9))


### Refactor & Chore

- **release:** Check ./ai WASM build and deps in release workflow ([c4451e4](https://github.com/Cyenoch/mygostack/commit/c4451e44b1ee26325a5edd0b62916d7e1ac18914))
- **oracle:** Format internal/oracle/oracle_test.go with gofmt ([5a47caa](https://github.com/Cyenoch/mygostack/commit/5a47caafd7fc9f230e952b070e5c977f9b49a009))
- **oracle:** Add Go 1.27 internal/oracle harness, project skill, and 8-package Model-Based Oracles ([34b55da](https://github.com/Cyenoch/mygostack/commit/34b55da2d6ea7cecc5eed6c9ee637a0b7dadf660))

## [v0.4.0](https://github.com/Cyenoch/mygostack/compare/v0.3.0...v0.4.0) — 2026-12-16


### Features

- **action:** Add held keys, hold-to-reveal hints, overrides, keycap parts, recorder, and key-up triggers ([2ba8074](https://github.com/Cyenoch/mygostack/commit/2ba80741e9e91ca4a2a8fbf21050059b6f0d005a))
- **site:** Overhaul Gallery visuals, Hero workbench, and zero-jitter playgrounds ([cbc3cbf](https://github.com/Cyenoch/mygostack/commit/cbc3cbf5fde9530cee2a494ea555edadb97f2411))
- **site:** Add standalone MyGo Stack docs and 11 live interactive playgrounds ([8873e94](https://github.com/Cyenoch/mygostack/commit/8873e94bd6ac15b20fb14face81879e41f4ca835))


### Documentation

- **readme:** Document action v0.4.0 hotkey capabilities ([f46bcb8](https://github.com/Cyenoch/mygostack/commit/f46bcb877e6b22aa4b1266aaa3ab2509015a046c))
- **assets:** Refresh README previews with overhauled Gallery screenshots ([32162db](https://github.com/Cyenoch/mygostack/commit/32162db6b897bc4164eb6fb6016cb1b14c234253))
- Redesign README with live playground previews and v0.3.0 guide ([0fbb433](https://github.com/Cyenoch/mygostack/commit/0fbb43307a27d0d3ec66d41a4e451d6fc15b6cdb))


### Refactor & Chore

- **release:** Add git-cliff config and automated release workflow ([baf6df5](https://github.com/Cyenoch/mygostack/commit/baf6df571c81a4761a0480be24bca1141e5e3015))
- **site:** Polish playground button and control labels ([128cb35](https://github.com/Cyenoch/mygostack/commit/128cb35647a688e4763e21d73cf8e892e8ed522c))
- **pages:** Build and deploy mygostack/site to GitHub Pages ([f84269d](https://github.com/Cyenoch/mygostack/commit/f84269d4b0c629a8cc3cee50d1ed080674d5040f))

## [v0.3.0](https://github.com/Cyenoch/mygostack/compare/v0.2.0...v0.3.0) — 2026-12-16


### Features

- **router:** Add search normalization, CSV codecs, Transform, and writer options ([7199704](https://github.com/Cyenoch/mygostack/commit/7199704605ffee7dea7d9d8346dcd8e52a3b363b))
- **action:** Add UseOverlayInput and OverlayInputOptions ([bd5138c](https://github.com/Cyenoch/mygostack/commit/bd5138cc87b4eabc9769f8c6787ad4e6f21edba1))
- **selection:** Add BindFocus, ClearFocus, and Key/KeyOf for zero-value keys ([c0ce751](https://github.com/Cyenoch/mygostack/commit/c0ce751b1c6859ee58986cbe7ee4dc32f8bad6fc))
- **fuzzy:** Unify value Pattern APIs and add HighlightSpans helpers ([5dc77c2](https://github.com/Cyenoch/mygostack/commit/5dc77c2906586dd450654bead4aa7a4dda8e13a1))
- **table:** Add ColumnsVersion, SetOrder, and multi-term cross-field GlobalFilter ([c631a2f](https://github.com/Cyenoch/mygostack/commit/c631a2f0f5ad99e9e021093bd39b9c66dfd72763))
- **fsm:** Add state-entry-scoped Machine.Run and Transition.Run workers ([a20d388](https://github.com/Cyenoch/mygostack/commit/a20d3887346051e4a418b29f169872309b984229))
- **db/persist:** Add cross-platform OpenApp and WithStoreName ([461aab3](https://github.com/Cyenoch/mygostack/commit/461aab3284451299d3b7a561c7fb6a24ec178d04))
- **form:** Add UseSubmit, submission hooks, Trimmed, and reactive Scope.ActiveWhen ([82f060b](https://github.com/Cyenoch/mygostack/commit/82f060bee08363e0d98b4db46bb5d1ae178ad5d1))


### Documentation

- **readme:** Update README for v0.3.0 APIs ([a03fe3b](https://github.com/Cyenoch/mygostack/commit/a03fe3b33d483a0def7ea6308824a533e53e6733))

## [v0.2.0](https://github.com/Cyenoch/mygostack/compare/v0.1.0...v0.2.0) — 2026-12-16


### Features

- **router:** Add SearchCodec.Err accessor ([6aa3c90](https://github.com/Cyenoch/mygostack/commit/6aa3c9053f68c69d7d1cfa41d148e97f91e10a27))
- **persist:** Defer OpenFile watch startup to App.OnReady ([7c0cd60](https://github.com/Cyenoch/mygostack/commit/7c0cd601f8a5962096c8e34f7c32a907f23e4c2d))
- **query:** Make Client.AttachApp safe before App.Run via App.OnReady ([15627b5](https://github.com/Cyenoch/mygostack/commit/15627b52e0d16a5d63198c96346d176753db5435))
- **pace:** Add Throttler.TriggerNow with timer-free cooldown ([0c92f59](https://github.com/Cyenoch/mygostack/commit/0c92f598659e0561892fb7ac3445be22741040d2))
- **selection:** Add Model.Replace, Model.Reset, and zero-alloc setReplace ([d7f69e8](https://github.com/Cyenoch/mygostack/commit/d7f69e8b1cd5bdb6658b703bfbb4dab8260d71e8))
- **table:** Add Table.Grouped() helper ([574c01a](https://github.com/Cyenoch/mygostack/commit/574c01a0814296beb876349da8bd8eb62bcc1292))
- **fuzzy:** Add FieldRangesInto, MatchFields, and WithMinScore ([5ef2990](https://github.com/Cyenoch/mygostack/commit/5ef2990f957668ba0e3d4537342e2941808791bd))


### Documentation

- **readme:** Document v0.2.0 dogfooding APIs ([3da2d23](https://github.com/Cyenoch/mygostack/commit/3da2d23551941b05f79574d97fb28a413c248d65))
- **history:** Clarify Stack.Peek and StateSignal cloning behavior ([59eddba](https://github.com/Cyenoch/mygostack/commit/59eddba9258c2ba4fe7427eb12ffe09a5b45f518))

## [v0.1.0](https://github.com/Cyenoch/mygostack/releases/tag/v0.1.0) — 2026-12-16


### Features

- **action:** Add Registry.Category, Conflicts(), and unified Clock.AfterFunc ([71481fe](https://github.com/Cyenoch/mygostack/commit/71481fee7fc7f271bbafd767a1fbc1b63df848b9))
- **db:** Simplify Persist/UseLive options, add UseStatus and Hub key enforcement ([091cf67](https://github.com/Cyenoch/mygostack/commit/091cf678c4b5c08329785896b7cefcf6968a4427))
- **fuzzy:** Add WithCrossFieldTerms multi-field matching option ([9e74992](https://github.com/Cyenoch/mygostack/commit/9e749928f8edd09c96ece383dcfaed70e8633224))
- **query:** Add SeedIfAbsent cold-cache seeding ([d6491c7](https://github.com/Cyenoch/mygostack/commit/d6491c710452b2d911c8bb585bea0aa4d811e621))
- **codegen:** Generate table projections, enum matches, actions and sqlc repositories ([97672fd](https://github.com/Cyenoch/mygostack/commit/97672fd7486516cf832493c570ef3fa90b7a8b4c))
- **fuzzy:** Add zero-alloc fuzzy matcher with MyGo Spans and TextRange helpers ([cb7e453](https://github.com/Cyenoch/mygostack/commit/cb7e45381a58345812447829ae98e3240d4da27c))
- **selection:** Add headless multi-selection and reconciliation model bridging ui.Set ([e972ce9](https://github.com/Cyenoch/mygostack/commit/e972ce916c5ee75dfe070685167dc83b10dd7fe9))
- **fsm:** Add type-safe enum state machine with state-scoped context cancellation ([78a2827](https://github.com/Cyenoch/mygostack/commit/78a282742de5426e74088bdfe252a7fc079b86cb))
- **history:** Add snapshot and command undo/redo stacks with monotonic savepoints ([65169c8](https://github.com/Cyenoch/mygostack/commit/65169c8f53262b810c2a2d2992ae361b88ef10f0))
- **action:** Add unified command registry, scope stack, and dynamic chord dispatcher ([cc63853](https://github.com/Cyenoch/mygostack/commit/cc63853049b50b632a43d8ca7f4930343e915f9c))
- **table:** Add zero-reflection headless table engine with memoized row pipeline ([0ed2ea1](https://github.com/Cyenoch/mygostack/commit/0ed2ea15b40a5c97e85d24c50452219d0f23d7d4))
- **pace:** Add debouncer, throttler, rate limiter, async queuer, and batcher ([baa1e4b](https://github.com/Cyenoch/mygostack/commit/baa1e4baab3c1368b88753ffd371dd370a162c5a))
- **db:** Add reactive local collections, cross-platform persistence, sqltx bridge, and sqlite example ([0da1732](https://github.com/Cyenoch/mygostack/commit/0da17324427a763d03aa48db5e4070711c6405c5))
- **codegen:** Add optional zero-reflection cmd/mygostackgen for form and router ([ed8841c](https://github.com/Cyenoch/mygostack/commit/ed8841cfc54a3ed581749541694331a5337f5963))
- **router:** Add single-parameter path shorthands and align keep-alive docs ([d8baa4f](https://github.com/Cyenoch/mygostack/commit/d8baa4f9cc68167c39af1ab26381efc73cba7297))
- **query:** Add atomic SetDataRollback and QueryDef.WithPlaceholder ([c33f1c4](https://github.com/Cyenoch/mygostack/commit/c33f1c444776e1f533dd68008a31e5013a760b03))
- **form:** Add Field.WithMatch binding sync equality and cross-field listening ([abe1785](https://github.com/Cyenoch/mygostack/commit/abe178519b29c7337fc674f3054f47d677c5da54))
- **form:** Add fluent API, built-in validators, SubmitWith, and fixes ([647674a](https://github.com/Cyenoch/mygostack/commit/647674a095f62472a2a1770270cf21ebb87cf9ff))
- **query:** Add UseMutation, UseKey, de-genericized options, and fixes ([5caf379](https://github.com/Cyenoch/mygostack/commit/5caf379e6e731ae11b8baf28ba5290eed1897681))
- **router:** Add projection schemas, transitions, keep-alive controls, and fixes ([e8e4a04](https://github.com/Cyenoch/mygostack/commit/e8e4a045b92af8a20e7dc4320b871c5bbbf93b46))
- **form:** Add pure windowless typed form FSM, owner-scoped binding, and ArrayField ([36ee4ec](https://github.com/Cyenoch/mygostack/commit/36ee4ecdad0960114ba50f343c01ecf5d0b5ab9f))
- **query:** Add typed query cache, ref-counted singleflight, multi-window clock/dispatcher, and 3-slot View ([cf0b4da](https://github.com/Cyenoch/mygostack/commit/cf0b4da203c4c2e66b58cc638044656b28c4fda0))
- **router:** Add typed router over ui.Router with segment trie, search codec, guards, and typed link ([2007ff0](https://github.com/Cyenoch/mygostack/commit/2007ff06b5606a149249533812d0b4850490698c))


### Bug Fixes

- **selection:** Align RepairClear focus consistency and native Select docs ([b06eb3b](https://github.com/Cyenoch/mygostack/commit/b06eb3bb20570fd10a2af6296dde33b12f1a811c))
- **form:** Release validating lock and clear pendingFn when idle revalidation panics ([095e836](https://github.com/Cyenoch/mygostack/commit/095e836059e30ca5d901c01d229d54cb7d2fbe5b))
- **router:** Track per-target approved blockers and preserve redirect count across Proceed ([2ec5354](https://github.com/Cyenoch/mygostack/commit/2ec5354791930909622c3f25a1869b255da101a7))
- **query:** Verify entry identity in SetData Equal loop and abort offline Prefetch Tags before insertion ([1e49ddd](https://github.com/Cyenoch/mygostack/commit/1e49dddb05ef2896dca5fed7816af1940b236dc5))
- **form:** Prevent re-entrant pendingFn double-consume and invalidate cached Valid on edit ([2667708](https://github.com/Cyenoch/mygostack/commit/2667708af2b2f6e7a485ae844a0261878be7d6b4))
- **router:** Address round-2 redirect blocker recheck, preload/back supersede, and escaped prefix keys ([92e71d9](https://github.com/Cyenoch/mygostack/commit/92e71d9ca8655fe6e9d9ab2f3f8cd9a7e58bba6d))
- **form:** Address round-2 strict Valid gating, nested array propagation, reorder error map, and slice tail GC ([7853d36](https://github.com/Cyenoch/mygostack/commit/7853d36eeb0b5e2e24566c1ddfe49e23d3fc6a49))
- **query:** Address round-2 poll join, lock-free callbacks, idle GC, batched refetch, and data-only SWR ([e7c80cd](https://github.com/Cyenoch/mygostack/commit/e7c80cde331ef1394148120b5640eb1d803e89e1))
- **router:** Resolve round-1 guard generation, history cap/norm, search snapshot, and slice findings ([1c4f04a](https://github.com/Cyenoch/mygostack/commit/1c4f04ae6e0649dc0bbc6dd978627290c528e354))
- **form:** Resolve round-1 array aggregation, AutoRebase snapshot, validation FSM, and panic findings ([2365069](https://github.com/Cyenoch/mygostack/commit/23650694fd641b5223da0cc2079f2fa63386fd33))
- **query:** Resolve round-1 concurrency, offline FSM, reflect removal, and GC/poll findings ([3a793f2](https://github.com/Cyenoch/mygostack/commit/3a793f27789b96d0286d5a018eb7a0a6e3710593))


### Documentation

- **mygostackgen:** Update generated db Use* signature in package doc ([9cd24a4](https://github.com/Cyenoch/mygostack/commit/9cd24a492477a898992d413cfe36f47847d701b0))
- **readme:** Sync v0.1.0 APIs, clocks, and examples ([244655a](https://github.com/Cyenoch/mygostack/commit/244655a08de7ca13094718f281cf2de72c0cd600))
- **readme:** Document all 11 MyGo Stack packages and verified benchmarks ([322d698](https://github.com/Cyenoch/mygostack/commit/322d698574681cff35ad47760899ff569f3dd7a6))
- **examples:** Add Notes CRUD manual/generated examples and update README ([45b734b](https://github.com/Cyenoch/mygostack/commit/45b734b1e4b58577c5cf93252e6ce23e30fd1f02))
- Update MyGo Stack README for v0.2 APIs and benchmarks ([430fc11](https://github.com/Cyenoch/mygostack/commit/430fc11d955b32e85c9f5ba4a6cf46edf29b4e2e))
- Use MyGo Stack product display name in README ([e57d265](https://github.com/Cyenoch/mygostack/commit/e57d26501c6ccdbd04a39d0d6ae85866af6d55e7))
- Clarify per-page search snapshot isolation in README ([dce7495](https://github.com/Cyenoch/mygostack/commit/dce74950c8d83614fe3588db00b8853617e7c484))


### Refactor & Chore

- **fsm:** Add fluent StateBuilder DSL and validate MachineOptions ([dbe57a9](https://github.com/Cyenoch/mygostack/commit/dbe57a9502467586d7de42a42411fb3d7754bf27))
- **table:** Adopt orthogonal ColumnOption, ColumnRef, and flex layout fixes ([4604559](https://github.com/Cyenoch/mygostack/commit/46045590ad2fe0d33ac17e504ed41fc6b0d03106))
- **history:** Add Snapshots builder and read-only ui.Reader signals ([eca59c5](https://github.com/Cyenoch/mygostack/commit/eca59c536a0d4a3ae07477ecf6a1e9c867152694))
- **go.mod:** Align minimum Go version to 1.27.3 ([077d8fd](https://github.com/Cyenoch/mygostack/commit/077d8fd61c68dde01b475a1426be4c97d584707b))
- Initialize github.com/Cyenoch/mygostack module with mygo v1.0.0-beta.13 ([25a5490](https://github.com/Cyenoch/mygostack/commit/25a5490babc408fa7dd6f68878bc164ea35b2b53))
