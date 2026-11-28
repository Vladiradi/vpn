import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  output: "standalone",
  async rewrites() {
    return [
      {
        source: "/api/:path*",
        destination: `${process.env.API_INTERNAL_URL || "http://localhost:8080"}/api/:path*`,
      },
      {
        source: "/sub/:path*",
        destination: `${process.env.API_INTERNAL_URL || "http://localhost:8080"}/sub/:path*`,
      },
    ];
  },
};

export default nextConfig;
