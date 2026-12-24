/**
 * The Docker quick start shown on the home and download pages. The Docker guide
 * explains the flags, the volume and what the browser build leaves out.
 */
export const dockerRunCommand = `docker run -d --name motty \\
  -p 8090:8090 \\
  -e MOTTY_PASSWORD=change-me \\
  -v motty-data:/data \\
  t8y2/motty-web:latest`;
