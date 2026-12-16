<h1 align="center">
Dubbo Admin
</h1>

[![Build](https://github.com/apache/dubbo-admin/actions/workflows/ci.yml/badge.svg)](https://github.com/apache/dubbo-admin/actions/workflows/ci.yml/badge.svg)
[![codecov](https://codecov.io/gh/apache/dubbo-admin/branch/develop/graph/badge.svg)](https://codecov.io/gh/apache/dubbo-admin)
![license](https://img.shields.io/badge/license-Apache--2.0-green.svg)

Dubbo Admin is the console designed for better visualization of Dubbo applications.

## Repositories
The main code repositories of Dubbo Admin include:

- [ui-vue3](./ui-vue3): Implements the **front-end interface** of Dubbo Admin.
- **Dubbo Admin Console**: Implemented in the [app](./app) and [pkg](./pkg) directories.  
  For more details, see the [app directory](https://github.com/apache/dubbo-admin/tree/develop/app).


## Quick Start

See the [0.8.0 release notes](RELEASE_NOTES.md) for the Linux bundles, Helm chart and multi-platform images.

The Kubernetes controller and the [workload agent](app/dubbo-agent) run in separate images. See the [image list and upgrade instructions](docs/platform.md#platform-images).

For Kubernetes deployments, see the [Dubbo platform guide](docs/platform.md) for installation, Java Triple discovery and traffic management with stock Istio.

Please refer to [official website](https://cn.dubbo.apache.org/zh-cn/overview/home/).

For the Kubernetes manifests, see [Kubernetes deployment](release/kubernetes/dubbo-system/README.md).

## Roadmap
Please refer to [RoadMap](https://github.com/apache/dubbo-admin/discussions/1300).

## Contributing

### Admin UI
- [Vue3](https://vuejs.org/) and [Vite](https://vite.dev/)
- [ui-vue3/README.md](https://github.com/apache/dubbo-admin/blob/develop/ui-vue3/README.md) for more detail

### Admin Server
- Golang, Gin, Kubernetes
- [docs/server-develop](https://github.com/apache/dubbo-admin/blob/develop/docs/server-develop.md) for more detail

### Other Information 
Refer to [CONTRIBUTING.md](https://github.com/apache/dubbo-admin/blob/develop/CONTRIBUTING.md)

## License
Apache License 2.0, see [LICENSE](https://github.com/apache/dubbo-admin/blob/develop/LICENSE).
