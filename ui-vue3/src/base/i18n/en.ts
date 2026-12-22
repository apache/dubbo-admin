/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import type { I18nType } from './type.ts'

const words: I18nType = {
  aiMemory: {
    title: 'My memories',
    add: 'Add memory',
    edit: 'Edit',
    delete: 'Delete',
    clear: 'Clear all memories',
    enable: 'Enable memory',
    disable: 'Disable memory',
    refresh: 'Refresh',
    more: 'Load more',
    empty: 'No saved memories',
    category: 'Category',
    project: 'Project',
    task: 'Task',
    value: 'Content',
    expiry: 'Expires at (local time)',
    source: 'Source',
    sourceUnavailable: 'Source conversation unavailable; content hidden',
    explicitSource: 'Explicitly saved by you',
    noExpiry: 'No expiry',
    expired: 'Expired',
    noProject: 'No project',
    noTask: 'No task',
    cancel: 'Cancel',
    save: 'Confirm and save',
    confirm: 'Confirm memory change',
    unknownCategory: 'Unsupported category',
    selectionHint:
      'Applies to the next message only. Without a selection, project and task memories are excluded.',
    retentionHint:
      'Memories apply across your conversations. Deleting a memory does not erase independent chat statements or past replies. Delete the source conversation to remove its canonical history.',
    confirmSave: 'Saving confirms this information for use in future matching conversations.',
    expiryHint: 'Optional. The server enforces the configured maximum lifetime.',
    readOnlyHint:
      'Advisory preference for read-only diagnosis; tool permissions remain server controlled.',
    validation:
      'Enter content, select a project for project background, and use a future expiry date.',
    conflictHint:
      'Your draft is preserved. Review the refreshed version before retrying, or discard the draft.',
    retryLatest: 'Keep my draft and retry with the latest version',
    retryRefresh: 'Refresh the latest version',
    discardDraft: 'Discard draft',
    recordMissing: 'This memory was deleted. Discard the draft or close this editor.',
    deleteMemory: 'Delete this memory',
    deleteHint:
      'Future conversations will no longer use this memory. Existing messages and replies will be kept.',
    clearHint:
      'All saved memories across all pages will be permanently deleted. Messages and replies will be kept.',
    disableHint:
      'Saved memories will be kept. You cannot use, add or edit them while memory is disabled.',
    enableHint: 'Matching memories will be available in future conversations.',
    disabledHint:
      'Memory is disabled. Saved records remain available for viewing, deletion and clearing.',
    categories: {
      language: 'Response language',
      style: 'Response style',
      background: 'Project background',
      priority: 'Diagnostic priority',
      readOnly: 'Read-only diagnosis'
    },
    tasks: {
      diagnosis: 'Diagnosis',
      configuration: 'Configuration',
      inspection: 'Inspection'
    },
    errors: {
      AUTHENTICATION_REQUIRED: 'Sign in again to manage memories.',
      MEMORY_INVALID:
        'Invalid memory. Check its category, applicability, expiry and content. Sensitive values and policy overrides are rejected.',
      MEMORY_VERSION_CONFLICT:
        'Memory changed elsewhere or this fact already exists. Refresh and review before trying again.',
      MEMORY_DISABLED: 'Memory is disabled. Refresh its settings.',
      MEMORY_NOT_FOUND: 'This memory no longer exists. Refresh the list.',
      RESOURCE_NOT_ACCESSIBLE: 'The selected project or source conversation is unavailable to you.',
      RESOURCE_EXHAUSTED:
        'Memory capacity has been reached. Delete unused records or shorten the content.',
      MEMORY_UNAVAILABLE: 'Memory storage is unavailable.',
      MEMORY_OPTIONS_UNAVAILABLE: 'Project options are unavailable.',
      NETWORK_ERROR: 'The request failed. Check your connection and retry.'
    }
  },
  aiChat: {
    clearHistory: 'Clear current chat',
    clearHistoryConfirm:
      'All messages in this conversation will be deleted. This cannot be undone. Other conversations will be kept.',
    deleteConversation: 'Delete conversation',
    cancel: 'Cancel',
    historyCleared: 'Current conversation cleared',
    title: 'Dubbo Admin AI',
    welcomeMessage: 'What would you like to troubleshoot?',
    welcomeTagline: 'Describe the problem or choose an example below.',
    placeholder: 'Ask a question or paste an error log…',
    inputTokens: 'Input tokens',
    outputTokens: 'Output tokens',
    totalTokens: 'Total tokens',
    newChat: 'New chat',
    history: 'History',
    thinking: 'Thinking...',
    errorTitle: 'Something went wrong',
    retry: 'Retry',
    historyTitle: 'Conversation history',
    emptyHistory: 'No conversation history',
    session: 'Session',
    messageCount: 'Messages',
    newSession: 'New session',
    delete: 'Delete',
    createSessionFailed: 'Failed to create a session',
    createSessionUnavailable: 'Unable to create a session. Please try again later.',
    sessionDeleted: 'Session deleted',
    deleteSessionFailed: 'Failed to delete the session',
    noRetryMessage: 'There is no message to retry',
    waitForResponse: 'Wait for the current response to finish',
    messageTooLarge: 'The message exceeds the 8 MiB limit. Shorten or split it before sending.',
    unknownStreamError: 'An unknown error occurred while processing the response',
    parseStreamError: 'The response was interrupted or incomplete. Please retry.',
    requestFailed: 'Failed to send the message. Please try again later.',
    stopReply: 'Stop receiving',
    replyTimedOut: 'The reply timed out. Please retry.',
    replyStopped:
      'Stopped receiving. The assistant may still be running. Check history for the result.',
    noRetryContext: 'No project or task selected',
    anotherDraft:
      'The chat is unavailable. Your draft is safe. Select New chat to switch to your other draft.',
    retryTarget: 'Retry original question',
    toolProgress: 'Using tools…',
    unavailableSession:
      'The previous chat is unavailable. Review your draft before sending it in the new chat.',
    retrySelection:
      'The previous selection is unavailable. Retry the original request or choose a new context.',
    networkError: 'Network connection failed. Check your connection and retry.',
    serverError: 'The server returned an error. Please try again later.',
    persistenceDegraded:
      'The answer was generated, but a storage error occurred. Check the conversation history before continuing.',
    processingError: 'Sorry, an error occurred while processing the message.',
    newChatCreated: 'New chat created',
    loadSessionFailed: 'Failed to load the session',
    errors: {
      SESSION_BUSY: 'This session is already processing another request. Please wait.',
      INTERACTION_IN_PROGRESS:
        'The original request is still processing. Please try again shortly.',
      IDEMPOTENCY_CONFLICT: 'This retry does not match the original request. Start a new message.',
      RESOURCE_EXHAUSTED:
        'Conversation storage is full. Clear old conversations or contact an administrator.',
      MESSAGE_TOO_LARGE: 'The message exceeds the 8 MiB limit. Shorten or split it before sending.',
      AUTHENTICATION_REQUIRED: 'Your session has expired. Sign in again and retry.',
      RESOURCE_NOT_ACCESSIBLE: 'This conversation is no longer available to your account.',
      SERVER_ERROR: 'The AI service returned an error. Please try again later.',
      NETWORK_ERROR: 'Network connection failed. Check your connection and retry.'
    },
    close: 'Close',
    questions: 'Quick questions',
    moreQuestions: 'More ideas',
    followUp: 'Follow up',
    checklist: 'Checklist',
    resetChecklist: 'Reset checklist',
    code: 'Code',
    copyCode: 'Copy code',
    usage: 'Token usage',
    copy: 'Copy answer',
    copied: 'Copied',
    copyFailed: 'Could not copy. Select the answer to copy it manually.',
    send: 'Send',
    shortcut: 'Enter to send · Shift + Enter for newline',
    followUps: {
      verify: {
        title: 'Verify this',
        content: 'How can I verify this? Which metrics and results should I look for?'
      },
      logs: {
        title: 'Which logs?',
        content: 'Which logs and fields should I provide to help narrow this down?'
      },
      example: {
        title: 'Show an example',
        content: 'Show a concrete Dubbo example based on this answer and explain the key details.'
      }
    },
    suggestions: {
      distribution: {
        title: 'Load balancing',
        content: 'What should I check when requests are unevenly distributed across instances?'
      },
      retry: {
        title: 'Duplicate calls',
        content: 'One order triggered two calls. How can I tell if a retry caused it?'
      },
      rollout: {
        title: 'Canary release',
        content: 'How do I check that only canary users reach the new version?'
      },
      pool: {
        title: 'Thread pools',
        content: 'The provider thread pool is full. Are calls slow or is concurrency too high?'
      },
      timeout: {
        title: 'RPC timeouts',
        content: 'How do I tell if one provider instance is causing timeouts?'
      },
      discovery: {
        title: 'Service discovery',
        content: 'A provider is registered. Why can’t the consumer find it?'
      },
      routing: {
        title: 'Traffic routing',
        content: 'How can I check if a tag routing rule is taking effect?'
      },
      config: {
        title: 'Configuration',
        content: 'Which timeout takes precedence, the method or service setting?'
      }
    }
  },
  loginDomain: {
    username: 'Username',
    password: 'Password',
    login: 'Login',
    authFail: 'Auth Fail'
  },
  aiContext: {
    title: 'Page context',
    nextMessage: 'Next message',
    include: 'Include page context',
    page: 'Page',
    mesh: 'Mesh',
    locale: 'Language',
    notSet: 'Not set',
    resourceScope: 'Resource scope',
    sections: 'Page information',
    noSections: 'No additional page information',
    truncated: 'Some information was omitted due to the size limit',
    unavailable: 'No context is available for this page',
    disabled: 'Disabled',
    section: {
      'cluster-overview': 'Cluster overview',
      'application-detail': 'Application details',
      'configuration-state': 'Current configuration',
      'dashboard-state': 'Dashboard state',
      'event-list': 'Events',
      'instance-detail': 'Instance details',
      'rule-content': 'Rule content',
      'search-results': 'Current list',
      'service-debug': 'Service debug',
      'service-detail': 'Service details',
      'topology-state': 'Topology',
      'unsaved-changes': 'Unsaved rule draft'
    },
    scope: {
      application: 'Application',
      service: 'Service',
      instance: 'Instance',
      rule: 'Rule'
    }
  },
  destinationRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  virtualServiceDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  dynamicConfigDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view',
    event: 'Event'
  },
  updateRoutingRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },

  routingRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view',
    ruleGranularity: 'Rule Granularity',
    objectOfAction: 'Action Object',
    version: 'Version',
    group: 'Group',
    force: 'Fault Tolerant',
    runtime: 'Runtime Effective',
    enabled: 'Enable Now',
    priority: 'Priority',
    routeList: 'Route List',
    route: 'Route',
    matchRequest: 'Request Match',
    matchConditionType: 'Match Condition Type',
    addMatchRequest: 'Add Request Match',
    routeDistribution: 'Route Distribution',
    addRoute: 'Add Route',
    addArgument: 'Add Argument',
    addAttachment: 'Add Attachment',
    addOther: 'Add Other',
    paramIndex: 'Parameter Index',
    relation: 'Relation',
    value: 'Value',
    operation: 'Operation',
    key: 'Key',
    fieldDesc: 'Field Description',
    desc: {
      objectOfAction: 'Action Object<br />Possible values: Dubbo application name or service name',
      ruleGranularity: 'Rule Granularity<br />Possible values: application, service',
      force:
        'Fault Tolerant<br />Possible values: true, false<br />Description: If true, an exception will be reported directly if no available address is found after routing filtering; if false, it will choose from available addresses to complete the RPC call',
      runtime:
        'Runtime Effective<br />Possible values: true, false<br />Description: If true, all routes under this rule will take effect in real time; if false, they will only take effect at startup'
    },
    service: 'Service',
    application: 'Application',
    anyRequest: 'Any Request',
    baseDesc: 'For {type} [{value}]',
    matchDesc: 'Match request [{condition}]',
    distributeDesc: 'Forward to [{condition}]',
    host: 'IP',
    method: 'Method',
    arguments: 'Arguments',
    attachments: 'Attachments',
    other: 'Other',
    createNewRoutingRule: 'Create New Conditional Routing Rule',
    warnDeleteRouteRule: 'Are you sure to delete this conditional routing rule?'
  },
  addRoutingRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  tagRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  updateTagRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  addTagRuleDomain: {
    YAMLView: 'YAML view',
    formView: 'Form view'
  },
  flowControlDomain: {
    actuatingRange: 'Actuating range',
    notSet: 'Not set',
    versionRecords: 'Version history',
    YAMLView: 'YAML View',
    addConfiguration: 'Add configuration',
    addConfigurationItem: 'Add configurationItem',
    addFilter: 'Add filter',
    configurationItem: 'Configuration item',
    scopeScreening: 'Scope screening',
    endOfAction: 'End of action',
    addLabel: 'Add label',
    actions: 'Actions',
    filterType: 'Filter type',
    labelName: 'Label name',
    formView: 'Form view',
    addMatch: 'Add match',
    addRouter: 'Add router',
    addressSubsetMatching: 'Address subset matching',
    value: 'Value',
    relation: 'Relation',
    parameter: 'Parameter',
    matchingDimension: 'Matching dimension',
    requestParameterMatching: 'Request parameter matching',
    ruleName: 'Rule name',
    actionObject: 'Action object',
    faultTolerantProtection: 'Fault-tolerant protection',
    runTimeEffective: 'Run time effective',
    ruleGranularity: 'Rule granularity',
    effectTime: 'Time of taking effect',
    enabledState: 'Enabled status',
    priority: 'Priority',
    off: 'off',
    on: 'on',
    opened: 'Opened',
    closed: 'Closed',
    enabled: 'Enabled',
    disabled: 'Disabled'
  },
  instanceDomain: {
    flowDisabled: 'Flow disabled',
    operatorLog: 'Operator log',
    enableAppInstanceLogs: 'Enable access logs for all instances of this application',
    appServiceRetries: 'Adjust the number of retries for the service provided by this application',
    appServiceLoadBalance:
      'Adjusting the load balancing strategy for application service provision',
    appServiceNegativeClusteringMethod:
      'Adjusting the clustering approach for application service provision',
    appServiceTimeout: 'Adjusting the timeout for application service provision',
    close: 'Close',
    enable: 'Enable',
    executionLog: 'ExecutionLog',
    loadBalance: 'LoadBalance',
    instanceIP: 'InstanceIP',
    clusterApproach: 'ClusterApproach',
    details: 'Detail',
    retryCount: 'RetryCount',
    timeout_ms: 'Timeout(ms)',
    monitor: 'Monitor',
    linkTracking: 'LinkTracking',
    configuration: 'Configuration',
    event: 'Event',
    instanceName: 'InstanceName',
    ip: 'Ip',
    name: 'Name',
    lifecycleState: 'Lifecycle State',
    deployState: 'Deploy State',
    deployCluster: 'Deploy Cluster',
    deployClusters: 'Deploy Clusters',
    registerState: 'Register State',
    registerCluster: 'Register Cluster',
    registryClusters: 'Registry Clusters',
    CPU: 'CPU',
    node: 'Node',
    memory: 'Memory',
    owningWorkload_k8s: 'Owning Workload(k8s)',
    creationTime_k8s: 'CreationTime(k8s)',
    startTime: 'StartTime',
    dubboPort: 'DubboPort',
    instanceImage_k8s: 'Image(k8s)',
    instanceLabel: 'Instance Label',
    whichApplication: 'Owning Application',
    healthExamination_k8s: 'Health Examination(k8s)',
    registerTime: 'RegisterTime',
    labels: 'Labels',
    startTime_k8s: 'StartTime(k8s)',
    instanceCount: 'Instance Count'
  },
  serviceDomain: {
    name: 'Name',
    timeout: 'Timeout',
    retryNum: 'Retry Num',
    sameAreaFirst: 'Same Area First',
    closed: 'Closed',
    opened: 'Opened',
    paramRoute: 'Param Route'
  },
  servicesDomain: {
    appName: 'Application Name',
    consumerAppName: 'Consumer Application Name',
    instanceCount: 'Instance Count',
    deployClusters: 'Deploy Clusters',
    registryClusters: 'Registry Clusters'
  },
  appServiceTimeout: 'Adjusting the timeout for application service provision',
  enableAppInstanceLogs: 'Enable access logs for all instances of this application',
  appServiceLoadBalance: 'Adjusting the load balancing strategy for application service provision',
  appServiceRetries: 'Adjusting the number of retries for application provided services',
  appServiceNegativeClusteringMethod:
    'Adjusting the negative clustering method for application service provision',
  executionLog: 'Execution Log',
  clusterApproach: 'Cluster Approach',
  retryCount: 'Retry Count',
  event: 'Event',
  configuration: 'Configuration',
  linkTracking: 'Link Tracking',
  monitor: 'Monitor',
  topology: 'Topology',
  details: 'Details',
  creationTime_k8s: 'creationTime(k8s)',
  dubboPort: 'Dubbo Port',
  whichApplication: 'application',
  registerTime: 'Register Time',
  startTime_k8s: 'Start Time(k8s)',
  readyTime_k8s: 'Ready Time(k8s)',
  registerStates: 'Register States',
  deployState: 'Deployment Status',
  owningWorkload_k8s: 'Owning Workload(k8s)',
  creationTime: 'Creation Time',
  nodeIP: 'Node IP',
  healthExamination: 'Health Examination',
  instanceImage_k8s: 'Image(k8s)',
  instanceLabel: 'Instance Label',
  instanceDetail: 'Instance Detail',
  state: 'State',
  memory: 'Memory',
  CPU: 'CPU',
  node: 'Node',
  labels: 'Labels',
  instanceIP: 'Instance IP',
  instanceName: 'Instance Name',
  instance: 'Instance',
  resourceDetails: 'Resource Details',
  service: 'Service',
  versionGroup: 'Version & Group',
  avgQPS: 'last 1min QPS',
  provider: 'Provider',
  subset: 'Group',
  avgRT: 'last 1min RT',
  requestTotal: 'last 1min request total',
  serviceSearch: 'Search Service',
  serviceGovernance: 'Routing Rule',
  trafficManagement: 'Traffic Management',
  routingRule: 'Condition Rule',
  tagRule: 'Tag Rule',
  meshRule: 'Mesh Rule',
  dynamicConfig: 'Dynamic Config',
  accessControl: 'Black White List',
  weightAdjust: 'Weight Adjust',
  loadBalance: 'Load Balance',
  serviceTest: 'Service Test',
  serviceMock: 'Service Mock',
  serviceMetrics: 'Service Metrics',
  serviceRelation: 'Service Relation',
  metrics: 'Metrics',
  relation: 'Relation',
  group: 'Group',
  serviceInfo: 'Service Info',
  providers: 'Providers',
  consumers: 'Consumers',
  common: 'Common',
  version: 'Version',
  app: 'Application',
  services: 'Services',
  application: 'Application',
  all: 'All',
  ip: 'IP',
  qps: 'qps',
  rt: 'rt',
  successRate: 'success rate',
  port: 'PORT',
  timeout: 'timeout(ms)',
  serialization: 'serialization',
  appName: 'Application Name',
  instanceNum: 'Instance Number',
  deployCluster: 'Deploy Cluster',
  registerCluster: 'Register Cluster',
  serviceName: 'Service Name',
  registrySource: 'Registry Source',
  instanceRegistry: 'Instance Registry',
  interfaceRegistry: 'Interface Registry',
  allRegistry: 'Instance / Interface Registry',
  operation: 'Operation',
  searchResult: 'Search Result',
  search: 'Search',
  methodName: 'Method Name',
  enabled: 'Enabled',
  disabled: 'Disabled',
  method: 'Method',
  weight: 'Weight',
  create: 'CREATE',
  save: 'SAVE',
  cancel: 'CANCEL',
  close: 'CLOSE',
  confirm: 'CONFIRM',
  ruleContent: 'RULE CONTENT',

  createNewTagRule: 'Create New Tag Rule',
  createNewMeshRule: 'Create New Mesh Rule',
  createNewDynamicConfigRule: 'Create New Dynamic Config Rule',
  createNewWeightRule: 'Create New Weight Rule',
  createNewLoadBalanceRule: 'Create new load balancing rule',
  createTimeoutRule: 'Create timeout rule',
  createRetryRule: 'Create timeout rule',
  createRegionRule: 'Create retry rule',
  createArgumentRule: 'Create argument routing rule',
  createMockCircuitRule: 'Create mock (circuit breaking) rule',
  createAccesslogRule: 'Create accesslog rule',
  createGrayRule: 'Create gray rule',
  createWeightRule: 'Create weighting rule',
  serviceIdHint: 'Service ID',
  view: 'View',
  edit: 'Edit',
  delete: 'Delete',
  searchRoutingRule: 'Search Routing Rule',
  searchAccess: 'Search Access Rule',
  searchWeightRule: 'Search Weight Adjust Rule',
  dataIdClassHint: 'Complete package path of service interface class',
  dataIdVersionHint:
    'The version of the service interface, which can be filled in according to the actual situation of the interface',
  dataIdGroupHint:
    'The group of the service interface, which can be filled in according to the actual situation of the interface',
  agree: 'Agree',
  disagree: 'Disagree',
  searchDynamicConfig: 'Search Dynamic Config',
  appNameHint: 'Application name the service belongs to',
  basicInfo: 'BasicInfo',
  metaData: 'MetaData',
  methodMetrics: 'Method Statistics',
  searchDubboService: 'Search Dubbo Services or applications',
  serviceSearchHint: 'Service ID, org.apache.dubbo.demo.api.DemoService, * for all services',
  ipSearchHint: 'Find all services provided by the target server on the specified IP address',
  appSearchHint:
    'Input an application name to find all services provided by one particular application, * for all',
  searchTagRule: 'Search Tag Rule by application name',
  searchMeshRule: 'Search Mesh Rule by application name',
  searchSingleMetrics: 'Search Metrics by IP',
  searchBalanceRule: 'Search Balancing Rule',
  noMetadataHint:
    'There is no metadata available, please update to Dubbo2.7, or check your config center configuration in application.properties, please check ',
  parameterList: 'parameterList',
  returnType: 'returnType',
  here: 'here',
  configAddress: 'https://github.com/apache/incubator-dubbo-admin/wiki/Dubbo-Admin-configuration',
  whiteList: 'White List',
  whiteListHint: 'White list IP address, divided by comma: 1.1.1.1,2.2.2.2',
  blackList: 'Black List',
  blackListHint: 'Black list IP address, divided by comma: 3.3.3.3,4.4.4.4',
  address: 'Address',
  weightAddressHint: 'IP addresses to set this weight, divided by comma: 1.1.1.1,2.2.2.2',
  weightHint: 'weight value, default is 100',
  methodHint: 'choose method of load balancing, * for all methods',
  strategy: 'Strategy',
  balanceStrategyHint: 'load balancing strategy',
  goIndex: 'Go To Index',
  releaseLater: 'will release later',
  later: {
    metrics: 'Metrics will release later',
    serviceTest: 'Service Test will release later',
    serviceMock: 'Service Mock will release later'
  },
  by: 'by ',
  $vuetify: {
    dataIterator: {
      rowsPerPageText: 'Items per page:',
      rowsPerPageAll: 'All',
      pageText: '{0}-{1} of {2}',
      noResultsText: 'No matching records found',
      nextPage: 'Next page',
      prevPage: 'Previous page'
    },
    dataTable: {
      rowsPerPageText: 'Rows per page:'
    },
    noDataText: 'No data available'
  },
  configManage: 'Configuration Management',
  configCenterAddress: 'ConfigCenter Address',
  searchDubboConfig: 'Search Dubbo Config',
  createNewDubboConfig: 'Create New Dubbo Config',
  scope: 'Scope',
  name: 'Name',
  warnDeleteConfig: ' Are you sure to Delete Dubbo Config: ',

  warnDeleteDynamicConfig: 'Are you sure to Delete dynamic config',
  warnDeleteBalancing: 'Are you sure to Delete load balancing',
  warnDeleteAccessControl: 'Are you sure to Delete access control',
  warnDeleteTagRule: 'Are you sure to Delete tag rule',
  warnDeleteMeshRule: 'Are you sure to Delete mesh rule',
  warnDeleteWeightAdjust: 'Are you sure to Delete weight adjust',
  configNameHint:
    "Application name the config belongs to, use 'global'(without quotes) for global config",
  configContent: 'Config Content',
  testMethod: 'Test Method',
  execute: 'EXECUTE',
  result: 'Result: ',
  success: 'SUCCESS',
  fail: 'FAIL',
  detail: 'Detail',
  more: 'More',
  copyUrl: 'Copy URL',
  copy: 'Copy',
  url: 'URL',
  copySuccessfully: 'Copied',
  test: 'Test',
  placeholders: {
    searchService: 'Search by service name'
  },
  placeholder: {
    searchService: 'Search by service name',
    typeAppName: 'Enter application name',
    typeInstanceIP: 'Enter instance IP',
    consumerAppName: 'Enter consumer application name',
    typeDefault: 'Please enter',
    typeRoutingRules: 'Search routing rules',
    searchAppNameOrIP: 'Search application, IP'
  },
  methods: 'Methods',
  testModule: {
    searchServiceHint:
      'Entire service ID, org.apache.dubbo.demo.api.DemoService, press Enter to search'
  },
  userName: 'User Name',
  password: 'Password',
  login: 'Login',
  apiDocs: 'API Docs',
  apiDocsRes: {
    dubboProviderIP: 'Dubbo Provider Ip',
    dubboProviderPort: 'Dubbo Provider Port',
    loadApiList: 'Load Api List',
    apiListText: 'Api List',
    apiForm: {
      missingInterfaceInfo: 'Missing interface information',
      getApiInfoErr: 'Exception in obtaining interface information',
      api404Err:
        'Interface name is incorrect, interface parameters and response information are not found',
      apiRespDecShowLabel: 'Response Description',
      apiNameShowLabel: 'Api Name',
      apiPathShowLabel: 'Api Path',
      apiMethodParamInfoLabel: 'Api method parameters',
      apiVersionShowLabel: 'Api Version',
      apiGroupShowLabel: 'Api Group',
      apiDescriptionShowLabel: 'Api Description',
      isAsyncFormLabel:
        'Whether to call asynchronously (this parameter cannot be modified, according to whether to display asynchronously defined by the interface)',
      apiModuleFormLabel: 'Api module (this parameter cannot be modified)',
      apiFunctionNameFormLabel: 'Api function name(this parameter cannot be modified)',
      registryCenterUrlFormLabel:
        'Registry address. If it is empty, Dubbo provider IP and port will be used for direct connection',
      paramNameLabel: 'Parameter name',
      paramPathLabel: 'Parameter path',
      paramDescriptionLabel: 'Description',
      paramRequiredLabel: 'This parameter is required',
      doTestBtn: 'Do Test',
      responseLabel: 'Response',
      responseExampleLabel: 'Response Example',
      apiResponseLabel: 'Api Response',
      LoadingLabel: 'Loading...',
      requireTip: 'There are required items not filled in',
      requireItemTip: 'This field is required',
      requestApiErrorTip:
        'There is an exception in the request interface. Please check the submitted data, especially the JSON class data and the enumeration part',
      unsupportedHtmlTypeTip: 'Temporarily unsupported form type',
      none: 'none'
    }
  },
  authFailed: 'Authorized failed,please login.',

  registryCenter: 'Registry',
  ruleList: 'Rule List',
  mockRule: 'Mock Rule',
  mockData: 'Mock Data',
  globalDisable: 'Global Disable',
  globalEnable: 'Global Enable',
  saveRuleSuccess: 'Save Rule Successfully',
  deleteRuleSuccess: 'Delete Rule Successfully',
  disableRuleSuccess: 'Disable Rule Successfully',
  enableRuleSuccess: 'Enable Rule Successfully',
  methodNameHint: 'The method name of Service',
  createMockRule: 'Create Mock Rule',
  editMockRule: 'Edit Mock Rule',
  deleteRuleTitle: 'Are you sure to delete this mock rule?',

  createTime: 'Create Time',
  lastModifiedTime: 'Last Modified Time',
  trafficTimeout: 'Timeout',
  trafficRetry: 'Retry',
  trafficRegion: 'Region Aware',
  trafficIsolation: 'Isolation',
  trafficWeight: 'Weight Percentage',
  trafficArguments: 'Arg Routing',
  trafficMock: 'Mock',
  trafficAccesslog: 'Accesslog',
  trafficHost: 'Host',
  homePage: 'Cluster Overview',
  serviceManagement: 'Dev & Test',
  resources: 'Resources',
  applications: 'Applications',
  instances: 'Instances',
  applicationDomain: {
    instanceCount: 'Instance Count',
    deployClusters: 'Deploy Clusters',
    registryClusters: 'Registry Clusters',
    registerClusters: 'Registry Clusters',
    registerModes: 'Register Modes',
    operatorLog: 'OperatorLog',
    flowWeight: 'FlowWeight',
    gray: 'Gray',
    detail: 'Detail',
    topology: 'Topology',
    instance: 'Instance',
    service: 'Service',
    monitor: 'Monitor',
    tracing: 'Tracing',
    config: 'Config',
    event: 'Event',
    appName: 'Application Name',
    rpcProtocols: 'Rpc Protocols',
    dubboVersions: 'Dubbo Versions',
    dubboPorts: 'Dubbo Ports',
    serialProtocols: 'Serial Protocols',
    appTypes: 'Application Types',
    images: 'Images',
    workloads: 'Workloads',
    deployCluster: 'Deploy Cluster',
    registerCluster: 'Register Cluster',
    registerMode: 'Register Mode'
  },
  searchDomain: {
    total: 'Total',
    unit: 'items'
  },
  messageDomain: {
    success: {
      copy: 'You have successfully copied a piece of information'
    }
  },
  ruleVersionDomain: {
    versionRecords: 'Version history',
    versionJson: 'Version JSON',
    versionDiff: 'Version Diff',
    currentRule: 'Current rule',
    latestRecorded: 'latest recorded',
    latestRecordedVersionBadge: 'latest recorded v{versionNo}',
    latestRecordedVersion: 'Latest recorded version',
    targetVersion: 'Target version',
    empty: 'No version records',
    view: 'View',
    diffCurrent: 'Diff current',
    rollback: 'Rollback',
    rollbackConfirmTitle: 'Confirm rollback',
    rollbackAppendHint:
      'Rollback creates a new version from the historical snapshot. Existing history is not modified.',
    rollbackReason: 'Rollback reason',
    rollbackReasonPlaceholder: 'Enter a rollback reason',
    rollbackReasonRequired: 'Rollback reason is required',
    rollbackSuccess: 'Rollback succeeded and created a new version',
    rollbackSuccessWithVersion: 'Rollback succeeded and created v{versionNo}',
    rollbackFailed: 'Rollback failed',
    diffFailed: 'Failed to load version diff',
    rollbackDeleteDisabled: 'Delete markers cannot be rolled back',
    source: 'Source',
    author: 'Author',
    createdAt: 'Created at',
    modifiedAt: 'Modified at',
    sourceAdmin: 'Console',
    sourceUpstream: 'Upstream',
    sourceBootstrap: 'Baseline',
    sourceRollback: 'Rollback',
    changeReason: 'Change reason',
    reason: 'Reason',
    none: 'None',
    reload: 'Reload',
    cancel: 'Cancel'
  },
  backHome: 'Back Home',
  noPageTip: 'Sorry, the page you visited does not exist.',
  globalSearchTip: 'Search ip, application, instance, service',
  none: 'No Select',
  debug: 'Debug',
  distribution: 'Distribution',
  tracing: 'Tracing',
  sceneConfig: 'Scene Config',
  eventExpiryHint: 'Expired events are not stored',

  provideService: 'Provide Service',
  dependentService: 'Dependent Service',
  submit: 'Submit',
  reset: 'Reset',
  refresh: 'Refresh',
  router: {
    resource: {
      app: {
        list: 'List'
      },
      ins: {
        list: 'List'
      },
      svc: {
        list: 'List'
      }
    }
  },
  form: {
    save: 'SAVE'
  }
}

export default words
