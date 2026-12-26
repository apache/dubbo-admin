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

import type { RouterMeta } from '@/router/RouterMeta'
import type { RouteRecordRaw } from 'vue-router'
import LayoutTab from '../layout/tab/layout_tab.vue'
import _ from 'lodash'
import AppTabHeaderSlot from '@/views/resources/applications/slots/AppTabHeaderSlot.vue'
import ServiceTabHeaderSlot from '@/views/resources/services/slots/ServiceTabHeaderSlot.vue'
import InstanceTabHeaderSlot from '@/views/resources/instances/slots/InstanceTabHeaderSlot.vue'
import AddConditionRuleTabHeaderSlot from '@/views/traffic/routingRule/slots/addConditionRuleTabHeaderSlot.vue'
import ConditionRuleDetailTabHeaderSlot from '@/views/traffic/routingRule/slots/conditionRuleDetailTabHeaderSlot.vue'
import UpdateConditionRuleTabHeaderSlot from '@/views/traffic/routingRule/slots/updateConditionRuleTabHeaderSlot.vue'
import AddTagRuleTabHeaderSlot from '@/views/traffic/tagRule/slots/addTagRuleTabHeaderSlot.vue'
import TagRuleDetailTabHeaderSlot from '@/views/traffic/tagRule/slots/tagRuleDetailTabHeaderSlot.vue'
import UpdateTagRuleTabHeaderSlot from '@/views/traffic/tagRule/slots/updateTagRuleTabHeaderSlot.vue'
import AddDCTabHeaderSlot from '@/views/traffic/dynamicConfig/slots/addDCTabHeaderSlot.vue'
import UpdateDCTabHeaderSlot from '@/views/traffic/dynamicConfig/slots/updateDCTabHeaderSlot.vue'

export declare type RouteRecordType = RouteRecordRaw & {
  key?: string
  name: string
  children?: RouteRecordType[]
  meta?: RouterMeta
}

export const routes: Readonly<RouteRecordType[]> = [
  {
    path: '/login',
    name: 'Login',
    component: () => import('@/Login.vue'),
    meta: {
      skip: true
    },
    children: []
  },
  {
    path: '/',
    name: 'Root',
    redirect: '/home',
    component: () => import('../layout/index.vue'),
    meta: {
      skip: true
    },
    children: [
      {
        path: '/home',
        name: 'homePage',
        component: () => import('../views/home/index.vue'),
        meta: {
          icon: 'DashboardOutlined'
        }
      },
      {
        path: '/resources',
        name: 'resources',
        meta: {
          icon: 'AppstoreOutlined'
        },
        children: [
          {
            path: '/applications',
            name: 'applications',
            component: LayoutTab,
            redirect: 'list',
            meta: {
              icon: 'CodeSandboxOutlined',
              tab_parent: true,
              slots: {
                header: AppTabHeaderSlot
              }
            },
            children: [
              {
                path: '/list',
                name: 'router.resource.app.list',
                component: () => import('../views/resources/applications/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/detail/:pathId',
                name: 'applicationDomain.detail',
                component: () => import('../views/resources/applications/tabs/detail.vue'),
                meta: {
                  tab: true,
                  icon: 'ProfileOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/topology/:pathId',
                name: 'applicationDomain.topology',
                component: () => import('../views/resources/applications/tabs/topology.vue'),
                meta: {
                  tab: true,
                  icon: 'DeploymentUnitOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/instance/:pathId',
                name: 'applicationDomain.instance',
                component: () => import('../views/resources/applications/tabs/instance.vue'),
                meta: {
                  tab: true,
                  icon: 'CloudServerOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/service/:pathId',
                name: 'applicationDomain.service',
                component: () => import('../views/resources/applications/tabs/service.vue'),
                meta: {
                  tab: true,
                  icon: 'ApiOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/monitor/:pathId',
                name: 'applicationDomain.monitor',
                component: () => import('../views/resources/applications/tabs/monitor.vue'),
                meta: {
                  tab: true,
                  icon: 'LineChartOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/tracing/:pathId',
                name: 'applicationDomain.tracing',
                component: () => import('../views/resources/applications/tabs/tracing.vue'),
                meta: {
                  tab: true,
                  icon: 'NodeIndexOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/log/:pathId',
                name: 'applicationDomain.log',
                component: () => import('../views/resources/applications/tabs/log.vue'),
                meta: {
                  tab: true,
                  icon: 'FileTextOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/config/:pathId',
                name: 'applicationDomain.config',
                component: () => import('../views/resources/applications/tabs/config.vue'),
                meta: {
                  tab: true,
                  icon: 'SettingOutlined',
                  back: '/resources/applications/list'
                }
              },
              {
                path: '/event/:pathId',
                name: 'applicationDomain.event',

                component: () => import('../views/resources/applications/tabs/event.vue'),
                meta: {
                  tab: true,
                  icon: 'CalendarOutlined',
                  back: '/resources/applications/list'
                }
              }
            ]
          },
          {
            path: '/instances',
            name: 'instances',
            component: LayoutTab,
            redirect: 'list',
            meta: {
              icon: 'CloudServerOutlined',
              tab_parent: true,
              slots: {
                header: InstanceTabHeaderSlot
              }
            },
            children: [
              {
                path: '/list',
                name: 'router.resource.ins.list',
                component: () => import('../views/resources/instances/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/detail/:name/:pathId?/:appName?',
                name: 'instanceDomain.details',
                component: () => import('../views/resources/instances/tabs/detail.vue'),
                meta: {
                  tab: true,
                  icon: 'ProfileOutlined',
                  back: '/resources/instances/list',
                  headerParamKey: 'appName'
                }
              },
              {
                path: '/monitor/:name/:pathId?/:appName?',
                name: 'instanceDomain.monitor',
                component: () => import('../views/resources/instances/tabs/monitor.vue'),
                meta: {
                  tab: true,
                  icon: 'LineChartOutlined',
                  back: '/resources/instances/list'
                }
              },
              {
                path: '/linktracking/:name/:pathId?/:appName?',
                name: 'instanceDomain.linkTracking',
                component: () => import('../views/resources/instances/tabs/linkTracking.vue'),
                meta: {
                  tab: true,
                  icon: 'NodeIndexOutlined',
                  back: '/resources/instances/list'
                }
              },
              {
                path: '/log/:name/:pathId?/:appName?',
                name: 'instanceDomain.log',
                component: () => import('../views/resources/instances/tabs/log.vue'),
                meta: {
                  tab: true,
                  icon: 'FileTextOutlined',
                  back: '/resources/instances/list'
                }
              },
              {
                path: '/configuration/:name/:pathId?/:appName?',
                name: 'instanceDomain.configuration',
                component: () => import('../views/resources/instances/tabs/configuration.vue'),
                meta: {
                  tab: true,
                  icon: 'SettingOutlined',
                  back: '/resources/instances/list'
                }
              },
              {
                path: '/event/:name/:pathId?/:appName?',
                name: 'instanceDomain.event',
                component: () => import('../views/resources/instances/tabs/event.vue'),
                meta: {
                  tab: true,
                  icon: 'CalendarOutlined',
                  back: '/resources/instances/list'
                }
              }
            ]
          },
          {
            path: '/services',
            name: 'services',
            redirect: 'list',
            component: LayoutTab,
            meta: {
              icon: 'ApiOutlined',
              tab_parent: true,
              slots: {
                header: ServiceTabHeaderSlot
              }
            },
            children: [
              {
                path: '/list',
                name: 'router.resource.svc.list',
                component: () => import('../views/resources/services/search.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/distribution/:pathId/:group?/:version?',
                name: 'distribution',
                component: () => import('../views/resources/services/tabs/distribution.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'BarChartOutlined'
                }
              },

              // Temporarily hidden
              // {
              //   path: '/detail/:pathId',
              //   name: 'detail',
              //   component: () => import('../views/resources/services/tabs/detail.vue'),
              //   meta: {
              //     tab: true
              //   }
              // },
              {
                path: '/debug/:pathId/:group?/:version?',
                name: 'debug',
                component: () => import('../views/resources/services/tabs/debug.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'BugOutlined'
                }
              },
              {
                path: '/topology/:pathId/:group?/:version?',
                name: 'topology',
                component: () => import('../views/resources/services/tabs/topology.vue'),
                meta: {
                  tab: true,
                  icon: 'DeploymentUnitOutlined',
                  back: '/resources/services/list'
                }
              },
              {
                path: '/monitor/:pathId/:group?/:version?',
                name: 'monitor',
                component: () => import('../views/resources/services/tabs/monitor.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'LineChartOutlined'
                }
              },
              {
                path: '/tracing/:pathId/:group?/:version?',
                name: 'tracing',
                component: () => import('../views/resources/services/tabs/tracing.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'NodeIndexOutlined'
                }
              },
              {
                path: '/sceneConfig/:pathId/:group?/:version?',
                name: 'sceneConfig',
                component: () => import('../views/resources/services/tabs/sceneConfig.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'SettingOutlined'
                }
              },
              {
                path: '/event/:pathId/:group?/:version?',
                name: 'event',
                component: () => import('../views/resources/services/tabs/event.vue'),
                meta: {
                  tab: true,
                  back: '/resources/services/list',
                  icon: 'CalendarOutlined'
                }
              }
            ]
          }
        ]
      },
      {
        path: '/traffic',
        name: 'trafficManagement',
        meta: {
          icon: 'ControlOutlined'
        },
        children: [
          {
            path: '/xds',
            name: 'managedServices',
            component: () => import('../views/traffic/xds/index.vue'),
            meta: { icon: 'ClusterOutlined' }
          },
          {
            path: '/routingRule',
            name: 'routingRule',
            redirect: 'index',
            component: LayoutTab,
            meta: {
              icon: 'BranchesOutlined',
              tab_parent: true,
              slots: {
                header: ConditionRuleDetailTabHeaderSlot
              }
            },
            children: [
              {
                path: '/index',
                name: 'routingRuleIndex',
                component: () => import('../views/traffic/routingRule/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/formview/:ruleName',
                name: 'routingRuleDomain.formView',
                component: () => import('../views/traffic/routingRule/tabs/formView.vue'),
                meta: {
                  tab: true,
                  icon: 'FormOutlined'
                }
              },
              {
                path: '/yamlview/:ruleName',
                name: 'routingRuleDomain.YAMLView',
                component: () => import('../views/traffic/routingRule/tabs/YAMLView.vue'),
                meta: {
                  tab: true,
                  icon: 'CodeOutlined'
                }
              }
            ]
          },
          {
            path: '/addRoutingRule',
            name: 'addRoutingRule',
            component: LayoutTab,
            redirect: 'addByFormView',
            meta: {
              tab_parent: true,
              hidden: true,
              slots: {
                header: AddConditionRuleTabHeaderSlot
              }
            },
            children: [
              {
                path: '/addByFormView',
                name: 'addRoutingRuleDomain.formView',
                component: () => import('../views/traffic/routingRule/tabs/addByFormView.vue'),
                meta: {
                  back: '/traffic/routingRule',
                  tab: true,
                  icon: 'FormOutlined'
                }
              },
              {
                path: '/addByYamlView',
                name: 'addRoutingRuleDomain.YAMLView',
                component: () => import('../views/traffic/routingRule/tabs/addByYAMLView.vue'),
                meta: {
                  back: '/traffic/routingRule',
                  tab: true,
                  icon: 'CodeOutlined'
                }
              }
            ]
          },
          {
            path: '/updateRoutingRule',
            name: 'updateRoutingRule',
            component: LayoutTab,
            meta: {
              tab_parent: true,
              hidden: true,
              slots: {
                header: UpdateConditionRuleTabHeaderSlot
              }
            },
            children: [
              {
                path: '/updateByFormView/:ruleName',
                name: 'updateRoutingRuleDomain.formView',
                component: () => import('../views/traffic/routingRule/tabs/updateByFormView.vue'),
                meta: {
                  tab: true,
                  icon: 'FormOutlined',
                  back: '/traffic/routingRule'
                }
              },
              {
                path: '/updateByYAMLView/:ruleName',
                name: 'updateRoutingRuleDomain.YAMLView',
                component: () => import('../views/traffic/routingRule/tabs/updateByYAMLView.vue'),
                meta: {
                  tab: true,
                  icon: 'CodeOutlined',
                  back: '/traffic/routingRule'
                }
              }
            ]
          },
          {
            path: '/tagRule',
            name: 'tagRule',
            redirect: 'index',
            component: LayoutTab,
            meta: {
              icon: 'TagOutlined',
              tab_parent: true,
              slots: {
                header: TagRuleDetailTabHeaderSlot
              }
            },
            children: [
              {
                path: '/index',
                name: 'tagRuleIndex',
                component: () => import('../views/traffic/tagRule/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/formview/:ruleName',
                name: 'tagRuleDomain.formView',
                component: () => import('../views/traffic/tagRule/tabs/formView.vue'),
                meta: {
                  tab: true,
                  icon: 'FormOutlined',
                  back: '/traffic/tagRule'
                }
              },
              {
                path: '/yamlview/:ruleName',
                name: 'tagRuleDomain.YAMLView',
                component: () => import('../views/traffic/tagRule/tabs/YAMLView.vue'),
                meta: {
                  tab: true,
                  icon: 'CodeOutlined'
                }
              }
            ]
          },
          {
            path: '/addTagRule',
            name: 'addTagRule',
            component: LayoutTab,
            meta: {
              tab_parent: true,
              hidden: true,
              slots: {
                header: AddTagRuleTabHeaderSlot
              }
            },
            children: [
              {
                path: '/addByFormView',
                name: 'addTagRuleDomain.formView',
                component: () => import('../views/traffic/tagRule/tabs/addByFormView.vue'),
                meta: {
                  tab: true,
                  icon: 'FormOutlined',
                  back: '/traffic/tagRule'
                }
              },
              {
                path: '/addByYAMLView',
                name: 'addTagRuleDomain.YAMLView',
                component: () => import('../views/traffic/tagRule/tabs/addByYAMLView.vue'),
                meta: {
                  tab: true,
                  icon: 'CodeOutlined',
                  back: '/traffic/tagRule'
                }
              }
            ]
          },
          {
            path: '/updateTagRule',
            name: 'updateTagRule',
            component: LayoutTab,
            meta: {
              tab_parent: true,
              hidden: true,
              slots: {
                header: UpdateTagRuleTabHeaderSlot
              }
            },
            children: [
              {
                path: '/updateByFormView/:ruleName',
                name: 'updateTagRuleDomain.formView',
                component: () => import('../views/traffic/tagRule/tabs/updateByFormView.vue'),
                meta: {
                  // hidden: true,
                  tab: true,
                  icon: 'FormOutlined',
                  back: '/traffic/tagRule'
                }
              },
              {
                path: '/updateByYAMLView/:ruleName',
                name: 'updateTagRuleDomain.YAMLView',
                component: () => import('../views/traffic/tagRule/tabs/updateByYAMLView.vue'),
                meta: {
                  // hidden: true,
                  tab: true,
                  icon: 'CodeOutlined',
                  back: '/traffic/tagRule'
                }
              }
            ]
          },
          {
            path: '/dynamicConfig',
            name: 'dynamicConfig',
            redirect: 'index',
            component: LayoutTab,
            meta: {
              icon: 'SlidersOutlined',
              tab_parent: true
            },
            children: [
              {
                path: '/index',
                name: 'dynamicConfigIndex',
                component: () => import('../views/traffic/dynamicConfig/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/formview/:pathId/:isEdit',
                name: 'dynamicConfigDomain.formView',
                component: () => import('../views/traffic/dynamicConfig/tabs/formView.vue'),
                meta: {
                  tab: true,
                  icon: 'FormOutlined',
                  back: '/traffic/dynamicConfig',
                  slots: {
                    header: UpdateDCTabHeaderSlot
                  }
                }
              },
              {
                path: '/yamlview/:pathId/:isEdit',
                name: 'dynamicConfigDomain.YAMLView',
                component: () => import('../views/traffic/dynamicConfig/tabs/YAMLView.vue'),
                meta: {
                  tab: true,
                  icon: 'CodeOutlined',
                  back: '/traffic/dynamicConfig',
                  slots: {
                    header: UpdateDCTabHeaderSlot
                  }
                }
              }
            ]
          },
          {
            path: '/affinityRule',
            name: 'affinityRule',
            component: () => import('../views/traffic/affinityRule/index.vue'),
            meta: {
              icon: 'ApartmentOutlined'
            }
          },
          {
            path: '/affinityRule/edit/:ruleName?',
            name: 'affinityRuleEditor',
            component: () => import('../views/traffic/affinityRule/editor.vue'),
            meta: { hidden: true, back: '/traffic/affinityRule' }
          },
          {
            path: '/scriptRule',
            name: 'scriptRule',
            component: () => import('../views/traffic/scriptRule/index.vue'),
            meta: {
              icon: 'CodeOutlined'
            }
          },
          {
            path: '/scriptRule/edit/:ruleName?',
            name: 'scriptRuleEditor',
            component: () => import('../views/traffic/scriptRule/editor.vue'),
            meta: { hidden: true, back: '/traffic/scriptRule' }
          }
          // {
          //   path: '/meshRule',
          //   name: 'meshRule',
          //   children: [
          //     {
          //       path: '/virtualService',
          //       name: 'virtualService',
          //       redirect: 'index',
          //       component: LayoutTab,
          //       meta: {
          //         tab_parent: true
          //       },
          //       children: [
          //         {
          //           path: '/index',
          //           name: 'virtualServiceIndex',
          //           component: () => import('../views/traffic/virtualService/index.vue'),
          //           meta: {
          //             hidden: true
          //           }
          //         },
          //         {
          //           path: '/formview/:ruleName',
          //           name: 'virtualServiceDomain.formView',
          //           component: () => import('../views/traffic/virtualService/tabs/formView.vue'),
          //           meta: {
          //             tab: true,
          //             icon: 'oui:apm-trace'
          //           }
          //         },
          //         {
          //           path: '/yamlview/:ruleName',
          //           name: 'virtualServiceDomain.YAMLView',
          //           component: () => import('../views/traffic/virtualService/tabs/YAMLView.vue'),
          //           meta: {
          //             tab: true,
          //             icon: 'oui:app-console'
          //           }
          //         }
          //       ]
          //     },
          //     {
          //       path: '/destinationRule',
          //       name: 'destinationRule',
          //       redirect: 'index',
          //       component: LayoutTab,
          //       meta: {
          //         tab_parent: true
          //       },
          //       children: [
          //         {
          //           path: '/index',
          //           name: 'destinationRuleIndex',
          //           component: () => import('../views/traffic/destinationRule/index.vue'),
          //           meta: {
          //             hidden: true
          //           }
          //         },
          //         {
          //           path: '/formview/:ruleName',
          //           name: 'destinationRuleDomain.formView',
          //           component: () => import('../views/traffic/destinationRule/tabs/formView.vue'),
          //           meta: {
          //             tab: true,
          //             icon: 'oui:apm-trace'
          //           }
          //         },
          //         {
          //           path: '/yamlview/:ruleName',
          //           name: 'destinationRuleDomain.YAMLView',
          //           component: () => import('../views/traffic/destinationRule/tabs/YAMLView.vue'),
          //           meta: {
          //             tab: true,
          //             icon: 'oui:app-console'
          //           }
          //         }
          //       ]
          //     }
          //   ]
          // }
        ]
      },
      {
        path: '/audit',
        name: 'operationAudit',
        component: () => import('../views/audit/index.vue'),
        meta: {
          icon: 'AuditOutlined'
        }
      },
      {
        path: '/common',
        name: 'commonDemo',
        redirect: 'tab',
        meta: {
          hidden: true,
          icon: 'PlayCircleOutlined'
        },
        children: [
          {
            path: '/tab',
            name: 'tabDemo',
            component: LayoutTab,
            redirect: 'index',
            meta: {
              icon: 'SlidersOutlined',
              tab_parent: true
            },
            children: [
              {
                path: '/index',
                name: 'tab_demo_index',
                component: () => import('../views/common/tab_demo/index.vue'),
                meta: {
                  hidden: true
                }
              },
              {
                path: '/tab1/:pathId',
                name: 'tab1',
                component: () => import('../views/common/tab_demo/tab1.vue'),
                meta: {
                  icon: 'ContainerOutlined',
                  tab: true
                }
              },
              {
                path: '/tab2/:pathId',
                name: 'tab2',
                component: () => import('../views/common/tab_demo/tab2.vue'),
                meta: {
                  icon: 'ContainerOutlined',
                  tab: true
                }
              }
            ]
          },
          {
            path: '/placeholder',
            name: 'placeholder_demo',
            component: () => import('../views/common/placeholder_demo/index.vue'),
            meta: {}
          }
        ]
      }
    ]
  },
  {
    path: '/:catchAll(.*)',
    name: 'notFound',
    component: () => import('../views/error/notFound.vue'),
    meta: {
      skip: true
    }
  }
]

function handlePath(...paths: any[]) {
  return paths.join('/').replace(/\/+/g, '/')
}

function handleRoutes(
  routes: readonly RouteRecordType[] | undefined,
  parent: RouteRecordType | undefined
) {
  if (!routes) return
  for (const route of routes) {
    if (parent) {
      route.path = handlePath(parent?.path, route.path)
    }
    if (route.redirect) {
      route.redirect = handlePath(route.path, route.redirect || '')
    }

    if (route.meta) {
      route.meta._router_key = _.uniqueId('__router_key')
      route.meta.parent = parent
      // fixme, its really useful for tab_router judging how to  show tab
      route.meta.skip = route.meta.skip === true ? true : false
    } else {
      route.meta = {
        _router_key: _.uniqueId('__router_key'),
        skip: false
      }
    }
    handleRoutes(route.children, route)
  }
}

handleRoutes(routes, undefined)
